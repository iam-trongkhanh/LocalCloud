package api

import "testing"

func TestShouldAuditFailure(t *testing.T) {
	tests := []struct {
		name   string
		status int
		code   string
		want   bool
	}{
		{name: "success", status: 200, code: "", want: false},
		{name: "unauthenticated", status: 401, code: "UNAUTHENTICATED", want: false},
		{name: "access denied", status: 403, code: "ACCESS_DENIED", want: false},
		{name: "validation", status: 400, code: "VALIDATION_ERROR", want: true},
		{name: "conflict", status: 409, code: "CONFLICT", want: true},
		{name: "internal", status: 500, code: "INTERNAL_ERROR", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldAuditFailure(tt.status, tt.code); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
