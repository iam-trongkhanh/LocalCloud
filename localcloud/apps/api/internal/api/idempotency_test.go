package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIdempotencyRouteIncludesMethodAndPath(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/vpcs?ignored=true", nil)
	if got := idempotencyRoute(req); got != "POST /v1/vpcs" {
		t.Fatalf("unexpected idempotency route: %s", got)
	}
}

func TestAdvisoryLockKeyIsDeterministic(t *testing.T) {
	a := advisoryLockKey("user-1", "POST /v1/vpcs", "key")
	b := advisoryLockKey("user-1", "POST /v1/vpcs", "key")
	c := advisoryLockKey("user-1", "POST /v1/vpcs", "other")
	if a != b {
		t.Fatal("expected identical inputs to produce identical lock keys")
	}
	if a == c {
		t.Fatal("expected different inputs to produce different lock keys")
	}
}
