// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package util

import "testing"

func TestDownloadAuthorization(t *testing.T) {
	t.Parallel()

	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.signature"
	tests := []struct {
		name  string
		token string
		want  string
	}{
		{name: "jwt", token: jwt, want: "Bearer " + jwt},
		{name: "api key", token: "0123456789abcdef", want: "Token 0123456789abcdef"},
		{name: "dotted non-jwt", token: "abc.def.ghi", want: "Token abc.def.ghi"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := DownloadAuthorization(tc.token); got != tc.want {
				t.Fatalf("DownloadAuthorization(%q) = %q, want %q", tc.token, got, tc.want)
			}
		})
	}
}
