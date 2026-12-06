package obtainium

import "testing"

func TestConvert(t *testing.T) {
	export := `{"schemaVersion":1,"apps":[
	 {"id":"app.organicmaps","url":"https://github.com/organicmaps/organicmaps","name":"Organic Maps","author":"OM",
	  "additionalSettings":"{\"apkFilterRegEx\":\"web-release\\\\.apk$\",\"includePrereleases\":false}"},
	 {"id":"org.a","url":"https://codeberg.org/x/y","additionalSettings":"{}"},
	 {"id":"org.b","url":"https://f-droid.org/packages/org.b/","additionalSettings":"{}"},
	 {"id":"com.play","url":"https://play.google.com/store/apps/details?id=com.play","additionalSettings":"{}"},
	 {"id":"org.inv","url":"https://github.com/o/r","additionalSettings":"{\"apkFilterRegEx\":\"x\",\"invertAPKFilter\":true}"}]}`
	apps, skipped, err := Convert([]byte(export))
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != 3 || len(skipped) != 2 {
		t.Fatalf("apps=%d skipped=%+v", len(apps), skipped)
	}
	if apps[0].Source != "github" || apps[0].APKFilter != `web-release\.apk$` || apps[1].Source != "forgejo" || apps[2].Source != "fdroid" {
		t.Fatalf("%+v", apps)
	}
	// Bare list (legacy) format.
	apps, _, err = Convert([]byte(`[{"id":"a.b","url":"https://github.com/o/r","additionalSettings":"{}"}]`))
	if err != nil || len(apps) != 1 {
		t.Fatalf("legacy: %v %v", err, apps)
	}
}
