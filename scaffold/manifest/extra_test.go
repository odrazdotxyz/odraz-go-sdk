package manifest

import (
	"encoding/json"
	"reflect"
	"testing"
)

// values reads the manifest file as plain JSON values.
func values(t *testing.T, d *memDrive) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(d.files[Path], &m); err != nil {
		t.Fatalf("%v in %q", err, d.files[Path])
	}
	return m
}

func TestPhotosKeepsTheArchiveSection(t *testing.T) {
	d := newDrive()
	d.dirs[Dir] = true
	d.files[Path] = []byte(`{"version":1,"later":{"n":12345678901234567},"sections":{"archive":{"endpoint":"https://s3.example.org","bucket":"b","prefix":"","note":["kept",true]}}}`)
	before := values(t, d)
	archive := before["sections"].(map[string]any)["archive"]
	check := func(when string) {
		t.Helper()
		after := values(t, d)
		if got := after["sections"].(map[string]any)["archive"]; !reflect.DeepEqual(got, archive) {
			t.Errorf("%s: archive section = %v, want %v", when, got, archive)
		}
		if !reflect.DeepEqual(after["later"], before["later"]) || string(d.files[Path]) == "" {
			t.Errorf("%s: top level lost: %s", when, d.files[Path])
		}
	}
	if err := SetSection(ctx, d, Photos, Section{Folder: "/Pictures"}); err != nil {
		t.Fatal(err)
	}
	check("set photos")
	if m, err := Read(ctx, d); err != nil || m.Sections[Photos].Folder != "/Pictures" {
		t.Fatalf("%+v %v", m, err)
	}
	if err := RemoveSection(ctx, d, Photos); err != nil {
		t.Fatal(err)
	}
	check("remove photos")
}

func TestUnknownSectionFieldsSurvive(t *testing.T) {
	d := newDrive()
	d.dirs[Dir] = true
	d.files[Path] = []byte(`{"version":1,"sections":{"photos":{"folder":"/a","hideInFiles":true,"sort":"taken"},"music":{"folder":"","shuffle":false,"hideInFiles":false}}}`)
	if err := Update(ctx, d, func(m *Manifest) error {
		s := m.Sections[Photos]
		s.Folder, s.HideInFiles = "/b", false
		m.Sections[Photos] = s
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sections := values(t, d)["sections"].(map[string]any)
	if got, want := sections["photos"], (map[string]any{"folder": "/b", "hideInFiles": false, "sort": "taken"}); !reflect.DeepEqual(got, want) {
		t.Errorf("photos = %v", got)
	}
	if got, want := sections["music"], (map[string]any{"folder": "", "shuffle": false, "hideInFiles": false}); !reflect.DeepEqual(got, want) {
		t.Errorf("music = %v", got)
	}
}

// A top-level field this version does not know keeps the file, even without sections.
func TestUnknownTopLevelKeepsTheFile(t *testing.T) {
	d := newDrive()
	d.dirs[Dir] = true
	d.files[Path] = []byte(`{"version":1,"later":true,"sections":{"photos":{"folder":"/a","hideInFiles":false}}}`)
	if err := RemoveSection(ctx, d, Photos); err != nil {
		t.Fatal(err)
	}
	if values(t, d)["later"] != true {
		t.Errorf("%s", d.files[Path])
	}
}
