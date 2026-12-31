package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestDefaultsAndSavedSettings(t *testing.T) {
	was := settingsFile
	t.Cleanup(func() { settingsFile = was })
	settingsFile = filepath.Join(t.TempDir(), "settings.json")
	file := settingsFile
	// no file: nothing is chosen yet, and the program asks for the source
	got, err := readSettings()
	if err == nil || !strings.Contains(err.Error(), "no source set") || !reflect.DeepEqual(got, settings{}) {
		t.Fatalf("without a settings file: %+v %v", got, err)
	}
	save(t, file, `{"source":"/mnt/a/libvirt.img","drop_shares":true}`)
	if got, err = readSettings(); err != nil || got.Source != "/mnt/a/libvirt.img" || !got.DropShares {
		t.Fatalf("control: the person's settings are not read: %+v %v", got, err)
	}
}

// The defaults are in the program: the repository has no settings.json, a file here could
// replace saved settings.
func noSettingsFile(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("settings.json"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no settings.json in the repository: %v", err)
	}
}

// save writes a person's settings.
func save(t *testing.T, file, mine string) {
	t.Helper()
	noSettingsFile(t)
	if err := os.WriteFile(file, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
}

// homepage, support and author are written once, in the listing; the page's build adds them
// to the manifest.
func TestListingFieldsOnce(t *testing.T) {
	read := func(file string) string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var listing struct{ Homepage, Support, Author string }
	if err := json.Unmarshal([]byte(read("plugins/vm-import.json")), &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Homepage == "" || listing.Support == "" || listing.Author == "" {
		t.Fatalf("the listing lacks one of them: %+v", listing)
	}
	if twice := regexp.MustCompile(`(?m)^\s*(homepage|author|support|donate):`).FindString(read("page/plugin.config.js")); twice != "" {
		t.Fatal("also written in page/plugin.config.js:", twice)
	}
	if !strings.Contains(read("page/vite.config.js"), "plugins/${config.name}.json") {
		t.Fatal("the build does not read the listing")
	}
}
