package server

import (
	"os"
	"strings"
	"testing"
)

func TestMobileCameraPolicy(t *testing.T) {
	s := newCompanionServer(t)
	rec := addRecorder(t, s, "device", "Test recorder")
	rec.Media.Onboard = true
	h := s.Handler()
	admin := v2Token(t, s, "owner", "Admin")
	op := v2Token(t, s, "viewer", "Operator")
	const path = "/api/v2/cameras"
	const body = `{"name":"Road","recorderId":"device","rtspUrl":"rtsp://127.0.0.1:18554/test","mobile":{}}`
	if code, _ := v2Call(t, h, "POST", path, op, body); code != 403 {
		t.Fatalf("operator %d", code)
	}
	for _, bad := range []string{strings.Replace(body, "device", "local", 1), strings.Replace(body, "{}", `{"automaticArchive":true}`, 1), strings.Replace(body, "{}", `{"approvedNetworks":["password"]}`, 1)} {
		if code, m := v2Call(t, h, "POST", path, admin, bad); code != 400 {
			t.Fatalf("invalid %d %v", code, m)
		}
	}
	code, m := v2Call(t, h, "POST", path, admin, body)
	if code != 201 {
		t.Fatalf("create %d %v", code, m)
	}
	p := m["mobile"].(map[string]any)
	if p["automaticArchive"] != false || p["retention"] != "keep" || p["persistentMetadata"] != true {
		t.Fatal(p)
	}
	data, err := os.ReadFile(rec.Media.ConfigPath)
	if err != nil || !strings.Contains(string(data), "%fZ") || !strings.Contains(string(data), "recordDeleteAfter: 0s") {
		t.Fatalf("onboard configuration: %v", err)
	}
	id := m["id"].(string)
	if code, _ := v2Call(t, h, "POST", path, admin, body); code != 400 {
		t.Fatalf("second assignment %d", code)
	}
	if code, _ := v2Call(t, h, "PATCH", path+"/"+id, admin, `{"recorderId":"local"}`); code != 400 {
		t.Fatalf("move %d", code)
	}
	edit := `{"mobile":{"automaticArchive":true,"archiveRecorderId":"local","approvedNetworks":["84c49eb4-7813-4b43-a908-e5643d83ba29"],"retention":"delay","delayHours":12,"persistentMetadata":false}}`
	if code, m := v2Call(t, h, "PATCH", path+"/"+id, admin, edit); code != 200 {
		t.Fatalf("edit %d %v", code, m)
	}
	s.ConnectRecorder("device", nil)
	code, m = v2Call(t, h, "GET", path+"/"+id, admin, "")
	if code != 200 {
		t.Fatal(code)
	}
	p = m["mobile"].(map[string]any)
	if p["automaticArchive"] != true || p["delayHours"] != float64(12) || p["persistentMetadata"] != false || m["recorderId"] != "device" {
		t.Fatal(p)
	}
}
