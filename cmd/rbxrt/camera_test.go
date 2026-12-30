package main

import (
	"encoding/json"
	"testing"
)

func TestAnswerPermissions(t *testing.T) {
	for _, c := range []struct {
		method string
		asked  []string
		camera bool
		want   string
	}{
		{"SupportsPermissions", []string{"CAMERA_ACCESS", "MICROPHONE_ACCESS"}, true, `{"permissions":["CAMERA_ACCESS"]}`},
		{"SupportsPermissions", []string{"CAMERA_ACCESS"}, false, `{"permissions":[]}`},
		{"HasPermissions", []string{"CAMERA_ACCESS"}, true, `{"missingPermissions":[],"status":"AUTHORIZED"}`},
		{"HasPermissions", []string{"MICROPHONE_ACCESS"}, true, `{"missingPermissions":["MICROPHONE_ACCESS"],"status":"DENIED"}`},
		{"PermissionsRequest", []string{"CAMERA_ACCESS"}, false, `{"missingPermissions":["CAMERA_ACCESS"],"status":"DENIED"}`},
		{"ShouldShowPermissionUpsell", []string{"CAMERA_ACCESS"}, true, `{"hiddenUpsellPermissions":["CAMERA_ACCESS"],"upsellStatus":"HIDE"}`},
	} {
		got, _ := json.Marshal(answerPermissions(c.method, c.asked, c.camera))
		if string(got) != c.want {
			t.Errorf("%s %v: got %s, want %s", c.method, c.asked, got, c.want)
		}
	}
}
