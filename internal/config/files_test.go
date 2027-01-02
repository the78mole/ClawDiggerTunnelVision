package config

import (
	"os"
	"reflect"
	"testing"
)

// The example, and what the installer writes: tests/test_install.py compares testdata/installed.yml with it.
func TestFilesOfAnInstallation(t *testing.T) {
	for _, path := range []string{"../../deploy/clawdigger.example.yml", "testdata/installed.yml"} {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		found, err := Parse(string(text))
		if err != nil || len(found.Unknown) > 0 || found.AppKeyFile != "/run/secrets/github-app.pem" || found.ModelKeyFile != "/run/secrets/anthropic-api-key" || found.Data != "/data" {
			t.Errorf("%s: %+v %v", path, found, err)
		}
		if path == "testdata/installed.yml" && (found.AppID != 4711 || found.Password == nil || found.Password.Name != "admin" ||
			!reflect.DeepEqual(found.Repositories, []string{"a/b", "a/c"}) || !reflect.DeepEqual(found.Publish, found.Repositories) || !reflect.DeepEqual(found.Limits.Hard, []string{"month"})) {
			t.Errorf("%+v", found)
		}
	}
}
