package devlinks

import (
	"slices"
	"testing"
)

func TestRefs(t *testing.T) {
	tests := []struct {
		text string
		want []string
	}{
		{"MDW-12", []string{"MDW-12"}},
		{"feature/mdw-12-login-crash", []string{"MDW-12"}},
		{"Fix MDW-12 and API2-7 (see MDW-12)", []string{"MDW-12", "API2-7"}},
		{"MDW-1 MDW-2", []string{"MDW-1", "MDW-2"}},
		{"utf-8, sha-256, x-1", []string{"UTF-8", "SHA-256"}},
		{"MDW-0 MDW-012 9AB-1 A-1", nil},
		{"XMDW-12x and MDW-12x", nil},
		{"", nil},
	}
	for _, tt := range tests {
		if got := Refs(tt.text); !slices.Equal(got, tt.want) {
			t.Errorf("Refs(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}

func TestClosingRefs(t *testing.T) {
	tests := []struct {
		text string
		want []string
	}{
		{"Fixes MDW-12", []string{"MDW-12"}},
		{"This closes mdw-3, MDW-4 and MDW-5.", []string{"MDW-3", "MDW-4", "MDW-5"}},
		{"Resolved: MDW-9", []string{"MDW-9"}},
		{"Related to MDW-12", nil},
		{"Prefix MDW-12, fixed later", nil},
		{"fixes\nMDW-1", []string{"MDW-1"}},
	}
	for _, tt := range tests {
		if got := ClosingRefs(tt.text); !slices.Equal(got, tt.want) {
			t.Errorf("ClosingRefs(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}
