package main

import "testing"

func TestManagedOnboardFixture(t *testing.T) {
	const listen = "127.0.0.1:39092"
	const management = "https://127.0.0.1:39091"
	const video = "http://127.0.0.1:39092"
	for _, tc := range []struct {
		name, listen, management, video string
		enabled, allowed                bool
	}{
		{"explicit loopback fixture", listen, management, video, true, true},
		{"default denied", listen, management, video, false, false},
		{"wildcard denied", ":39092", management, video, true, false},
		{"tailnet listener denied", "100.64.0.1:39092", management, video, true, false},
		{"remote management denied", listen, "https://100.64.0.2:39091", video, true, false},
		{"remote video denied", listen, management, "http://100.64.0.1:39092", true, false},
		{"missing video denied", listen, management, "", true, false},
		{"remote DNS denied", listen, "https://localhost:39091", video, true, false},
		{"wrong scheme denied", listen, "http://127.0.0.1:39091", video, true, false},
		{"URL userinfo denied", listen, "https://user@127.0.0.1:39091", video, true, false},
		{"URL path denied", listen, management, video + "/v", true, false},
		{"IPv6 loopback", "[::1]:39092", "https://[::1]:39091", "http://[::1]:39092", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkManagedOnboardFixture(tc.enabled, tc.listen, tc.management, tc.video); (err == nil) != tc.allowed {
				t.Fatalf("unexpected decision: %v", err)
			}
		})
	}
}
