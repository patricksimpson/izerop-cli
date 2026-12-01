package api

import "testing"

func TestResolveDropUploadURL(t *testing.T) {
	cases := []struct {
		base    string
		input   string
		want    string
		wantErr bool
	}{
		{"https://izerop.com", "ab12cd34", "https://izerop.com/u/ab12cd34/upload", false},
		{"https://izerop.com/", "/u/ab12cd34", "https://izerop.com/u/ab12cd34/upload", false},
		{"https://izerop.com", "https://izerop.com/u/ab12cd34", "https://izerop.com/u/ab12cd34/upload", false},
		{"https://izerop.com", "https://izerop.com/u/ab12cd34/", "https://izerop.com/u/ab12cd34/upload", false},
		{"https://izerop.com", "https://izerop.com/u/ab12cd34/upload", "https://izerop.com/u/ab12cd34/upload", false},
		{"", "ab12cd34", "https://izerop.com/u/ab12cd34/upload", false},
		{"https://izerop.com", "", "", true},
		{"https://izerop.com", "https://izerop.com/not-a-drop", "", true},
	}

	for _, tc := range cases {
		got, err := ResolveDropUploadURL(tc.base, tc.input)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ResolveDropUploadURL(%q, %q) expected error, got %q", tc.base, tc.input, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ResolveDropUploadURL(%q, %q) unexpected error: %v", tc.base, tc.input, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ResolveDropUploadURL(%q, %q) = %q, want %q", tc.base, tc.input, got, tc.want)
		}
	}
}
