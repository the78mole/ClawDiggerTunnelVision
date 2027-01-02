package starter

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/config"
)

// The last version in Python wrote down the case. It is a fixed example, so that the file and the texts do not change by accident.
func TestAsRecorded(t *testing.T) {
	data, err := os.ReadFile("testdata/starter.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	if got := []string{Branch, Title, Body(), Text}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
}

// @relation(REV-090, scope=function)
func TestFileHasTheDefaults(t *testing.T) {
	service, err := config.Parse("github: {app_id: 1, private_key_file: /k}\nrepositories: [a/b]\ncontrol: /c\n")
	if err != nil {
		t.Fatal(err)
	}
	with, err := service.ForRepository(config.Files[0], Text)
	if err != nil || len(with.Unknown) != 0 {
		t.Fatal(with.Unknown, err)
	}
	without, err := service.ForRepository(config.Files[0], "")
	if err != nil || !reflect.DeepEqual(with, without) {
		t.Errorf("%+v\n%+v %v", with, without, err)
	}
}
