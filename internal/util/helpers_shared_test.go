// Copyright Cloudsmith Ltd 2026
// SPDX-License-Identifier: MPL-2.0

package util

import "testing"

func TestSuppressCaseDifference(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		oldValue string
		newValue string
		want     bool
	}{
		{name: "same value", oldValue: "name:^example", newValue: "name:^example", want: true},
		{name: "case only", oldValue: "format:npm and name:^example", newValue: "format:npm AND name:^Example", want: true},
		{name: "different value", oldValue: "name:^example", newValue: "name:^other", want: false},
		{name: "create", oldValue: "", newValue: "name:^Example", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SuppressCaseDifference("package_query", tc.oldValue, tc.newValue, nil); got != tc.want {
				t.Fatalf("expected %t, got %t", tc.want, got)
			}
		})
	}
}
