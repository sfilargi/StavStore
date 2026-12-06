// Package apk extracts manifest data, signer and icon from APK files.
package apk

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/avast/apkparser"
	"github.com/avast/apkverifier"
)

const androidNS = "http://schemas.android.com/apk/res/android"

// Permission is a uses-permission entry.
type Permission struct {
	Name   string
	MaxSDK int
	SDK23  bool
}

// Info is everything StavStore needs from an APK.
type Info struct {
	Package     string
	VersionCode int64
	VersionName string
	MinSDK      int
	TargetSDK   int
	MaxSDK      int
	Permissions []Permission
	Features    []string
	NativeCode  []string
	Signer      string // lowercase hex SHA-256 of the signing certificate (DER)
	SHA256      string // lowercase hex SHA-256 of the file
	Size        int64
	Label       string
	IconPNG     []byte // best-effort launcher icon (PNG), may be nil
}

// Inspect parses and verifies an APK. The signature must verify.
// DeviceSDK is the Android API level of the phones the repo serves (GrapheneOS on Android 16 = 36). It selects
// the effective signer of APKs that rotate keys with APK Signature Scheme v3.1. Set from env DEVICE_SDK.
var DeviceSDK = 36

func Inspect(file string) (*Info, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	info := &Info{SHA256: hex.EncodeToString(h.Sum(nil)), Size: st.Size()}

	enc := &manifestEncoder{info: info}
	zipErr, _, manErr := apkparser.ParseApk(file, enc)
	if zipErr != nil {
		return nil, fmt.Errorf("not a valid APK (zip): %w", zipErr)
	}
	if manErr != nil {
		return nil, fmt.Errorf("manifest: %w", manErr)
	}
	if info.Package == "" || info.VersionCode == 0 {
		return nil, errors.New("manifest: missing package or versionCode")
	}
	if info.MinSDK == 0 {
		info.MinSDK = 1
	}
	if info.TargetSDK == 0 {
		info.TargetSDK = info.MinSDK
	}

	res, err := apkverifier.Verify(file, nil)
	if err != nil && !errors.Is(err, apkverifier.ErrMixedDexApkFile) {
		return nil, fmt.Errorf("signature verification failed: %w", err)
	}
	if errors.Is(err, apkverifier.ErrMixedDexApkFile) {
		return nil, fmt.Errorf("rejected: APK contains prepended DEX (Janus): %w", err)
	}
	cert := signingCert(res)
	if cert == nil {
		return nil, errors.New("no signing certificate found")
	}
	// APK Signature Scheme v3.1 (key rotation targeted at newer SDKs): the signer Android reports as
	// apkContentsSigners depends on the device SDK. Use the one effective on DeviceSDK, which is what the
	// client compares against on the phone.
	if devRes, devErr := apkverifier.VerifyWithSdkVersion(file, nil, int32(DeviceSDK), int32(DeviceSDK)); devErr == nil {
		if c := signingCert(devRes); c != nil {
			cert = c
		}
	}
	sum := sha256.Sum256(cert)
	info.Signer = hex.EncodeToString(sum[:])

	zr, err := zip.OpenReader(file)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	info.NativeCode = nativeCode(&zr.Reader)
	info.IconPNG = findIcon(&zr.Reader, enc.iconPath)
	return info, nil
}

// signingCert returns the DER of the current signing certificate. For v3 key rotation the
// last certificate of the lineage is the one Android reports as apkContentsSigners.
func signingCert(res apkverifier.Result) []byte {
	if len(res.SignerCerts) == 0 {
		return nil
	}
	_, c := apkverifier.PickBestApkCert(res.SignerCerts)
	if c == nil {
		return nil
	}
	return c.Raw
}

func nativeCode(zr *zip.Reader) []string {
	set := map[string]bool{}
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "lib/") || !strings.HasSuffix(f.Name, ".so") {
			continue
		}
		parts := strings.Split(f.Name, "/")
		if len(parts) >= 3 && parts[1] != "" {
			set[parts[1]] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// findIcon returns PNG bytes for the launcher icon. If the manifest icon resolves to an
// adaptive-icon XML, it falls back to the highest-density PNG with the same base name.
func findIcon(zr *zip.Reader, iconPath string) []byte {
	if iconPath == "" {
		return nil
	}
	read := func(name string) []byte {
		for _, f := range zr.File {
			if f.Name == name {
				rc, err := f.Open()
				if err != nil {
					return nil
				}
				defer rc.Close()
				b, err := io.ReadAll(io.LimitReader(rc, 4<<20))
				if err != nil {
					return nil
				}
				return b
			}
		}
		return nil
	}
	if strings.HasSuffix(iconPath, ".png") {
		if b := read(iconPath); isPNG(b) {
			return b
		}
	}
	base := strings.TrimSuffix(path.Base(iconPath), path.Ext(iconPath))
	rank := []string{"xxxhdpi", "xxhdpi", "xhdpi", "hdpi", "mdpi"}
	best, bestRank := "", len(rank)
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "res/") || path.Base(f.Name) != base+".png" {
			continue
		}
		dir := path.Dir(f.Name)
		for i, r := range rank {
			if strings.Contains(dir, r) && i < bestRank {
				best, bestRank = f.Name, i
			}
		}
		if best == "" {
			best = f.Name
		}
	}
	if best != "" {
		if b := read(best); isPNG(b) {
			return b
		}
	}
	return nil
}

func isPNG(b []byte) bool {
	return len(b) > 8 && string(b[1:4]) == "PNG"
}

type manifestEncoder struct {
	info     *Info
	iconPath string
	depth    int
}

func attr(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name && (a.Name.Space == androidNS || a.Name.Space == "") {
			return a.Value
		}
	}
	return ""
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func (m *manifestEncoder) EncodeToken(t xml.Token) error {
	switch se := t.(type) {
	case xml.StartElement:
		m.depth++
		switch se.Name.Local {
		case "manifest":
			if m.depth == 1 {
				m.info.Package = attr(se, "package")
				vc, _ := strconv.ParseInt(attr(se, "versionCode"), 10, 64)
				// versionCodeMajor (API 28+) occupies the upper 32 bits.
				if major := attr(se, "versionCodeMajor"); major != "" {
					mj, _ := strconv.ParseInt(major, 10, 64)
					vc = mj<<32 | (vc & 0xffffffff)
				}
				m.info.VersionCode = vc
				m.info.VersionName = attr(se, "versionName")
			}
		case "uses-sdk":
			m.info.MinSDK = atoi(attr(se, "minSdkVersion"))
			m.info.TargetSDK = atoi(attr(se, "targetSdkVersion"))
			m.info.MaxSDK = atoi(attr(se, "maxSdkVersion"))
		case "uses-permission", "uses-permission-sdk-23", "uses-permission-sdk-m":
			if n := attr(se, "name"); n != "" {
				m.info.Permissions = append(m.info.Permissions, Permission{
					Name: n, MaxSDK: atoi(attr(se, "maxSdkVersion")), SDK23: se.Name.Local != "uses-permission",
				})
			}
		case "uses-feature":
			if n := attr(se, "name"); n != "" && attr(se, "required") != "false" {
				m.info.Features = append(m.info.Features, n)
			}
		case "application":
			m.info.Label = attr(se, "label")
			m.iconPath = attr(se, "icon")
			if m.iconPath == "" {
				m.iconPath = attr(se, "roundIcon")
			}
		}
	case xml.EndElement:
		m.depth--
	}
	return nil
}

func (m *manifestEncoder) Flush() error { return nil }
