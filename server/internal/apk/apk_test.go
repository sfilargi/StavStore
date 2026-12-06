package apk

import "testing"

func TestInspectFixture(t *testing.T) {
	info, err := Inspect("../../testdata/rotation_37.apk")
	if err != nil {
		t.Fatal(err)
	}
	if info.Package != "com.programminghoch10.RotationControl" || info.VersionCode != 37 {
		t.Fatalf("got %s %d", info.Package, info.VersionCode)
	}
	if info.Signer != "70692bac877fad4481f01c181125ebb66d0e234f45f7e88e4200fb566c7207c9" {
		t.Fatalf("signer %s", info.Signer)
	}
	if info.SHA256 != "96512ce9041d9b32aa25bb80aeac3ef0ceec05fef1fcab3d6d45f6c5dbe18ef6" {
		t.Fatalf("sha %s", info.SHA256)
	}
	if info.TargetSDK != 33 || info.MinSDK == 0 || info.VersionName == "" {
		t.Fatalf("sdk/version: %+v", info)
	}
	if len(info.NativeCode) != 0 {
		t.Fatalf("unexpected native code %v", info.NativeCode)
	}
	t.Logf("label=%q min=%d perms=%v icon=%d bytes", info.Label, info.MinSDK, info.Permissions, len(info.IconPNG))
}

func TestInspectRejectsGarbage(t *testing.T) {
	if _, err := Inspect("apk.go"); err == nil {
		t.Fatal("expected error for non-APK")
	}
}
