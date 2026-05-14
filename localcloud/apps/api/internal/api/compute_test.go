package api

import "testing"

func TestNextPrivateIPv4ReservesNetworkGatewayDNSAndBroadcast(t *testing.T) {
	ip, err := nextPrivateIPv4("10.0.1.0/29", map[string]bool{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ip != "10.0.1.3" {
		t.Fatalf("expected first allocatable IP to skip .0, .1, .2; got %s", ip)
	}

	ip, err = nextPrivateIPv4("10.0.1.0/29", map[string]bool{"10.0.1.3": true, "10.0.1.4": true, "10.0.1.5": true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ip != "10.0.1.6" {
		t.Fatalf("expected allocator to avoid used IPs and broadcast; got %s", ip)
	}

	if _, err := nextPrivateIPv4("10.0.1.0/30", map[string]bool{}); err == nil {
		t.Fatal("expected /30 to be exhausted after reserved addresses")
	}
}

func TestValidateRequiredEnv(t *testing.T) {
	if err := validateRequiredEnv([]byte(`{"required":["POSTGRES_PASSWORD"]}`), map[string]string{"POSTGRES_PASSWORD": "dev"}); err != nil {
		t.Fatalf("expected required env to pass: %v", err)
	}
	if err := validateRequiredEnv([]byte(`{"required":["POSTGRES_PASSWORD"]}`), map[string]string{}); err == nil {
		t.Fatal("expected missing required env to fail")
	}
	if err := validateRequiredEnv([]byte(`{"anyOf":["MYSQL_ROOT_PASSWORD","MYSQL_ALLOW_EMPTY_PASSWORD"]}`), map[string]string{"MYSQL_ALLOW_EMPTY_PASSWORD": "yes"}); err != nil {
		t.Fatalf("expected anyOf env to pass: %v", err)
	}
	if err := validateRequiredEnv([]byte(`{"anyOf":["MYSQL_ROOT_PASSWORD","MYSQL_ALLOW_EMPTY_PASSWORD"]}`), map[string]string{"MYSQL_ALLOW_EMPTY_PASSWORD": "true"}); err == nil {
		t.Fatal("MYSQL_ALLOW_EMPTY_PASSWORD must be explicitly yes")
	}
}

func TestInstanceTypeCompatibilityForDevOpsImages(t *testing.T) {
	medium := instanceType{ID: "lc.medium", VCPU: 2, MemoryMB: 2048}
	large := instanceType{ID: "lc.large", VCPU: 2, MemoryMB: 4096}
	xlarge := instanceType{ID: "lc.xlarge", VCPU: 4, MemoryMB: 8192}
	twoXL := instanceType{ID: "lc.2xlarge", VCPU: 6, MemoryMB: 12288}

	if instanceTypeAtLeast(medium, large) {
		t.Fatal("Jenkins minimum lc.large must reject lc.medium")
	}
	if !instanceTypeAtLeast(large, large) {
		t.Fatal("Jenkins minimum lc.large should allow lc.large")
	}
	if instanceTypeAtLeast(large, xlarge) {
		t.Fatal("SonarQube minimum lc.xlarge must reject lc.large")
	}
	if !instanceTypeAtLeast(twoXL, xlarge) {
		t.Fatal("lc.2xlarge should satisfy lc.xlarge minimum")
	}
}

func TestSensitiveEnvRedaction(t *testing.T) {
	env := redactEnv(map[string]string{
		"APP_ENV":            "dev",
		"POSTGRES_PASSWORD":  "supersecret",
		"ACCESS_TOKEN_VALUE": "token",
	})
	if env["APP_ENV"] != "dev" {
		t.Fatal("non-sensitive env should remain visible")
	}
	if env["POSTGRES_PASSWORD"] != "********" || env["ACCESS_TOKEN_VALUE"] != "********" {
		t.Fatal("sensitive env values must be redacted")
	}
}

func TestProviderFailureCodeMapping(t *testing.T) {
	tests := []struct {
		reason string
		code   string
	}{
		{"IMAGE_PULL_FAILED: denied", "IMAGE_PULL_FAILED"},
		{"provider resource missing", "RESOURCE_DRIFT_DETECTED"},
		{"Docker daemon unavailable or socket not mounted", "PROVIDER_UNAVAILABLE"},
		{"context deadline exceeded timeout", "PROVIDER_TIMEOUT"},
		{"container name conflict", "PROVIDER_OPERATION_FAILED"},
	}
	for _, tt := range tests {
		code, _ := providerFailureCode(tt.reason)
		if code != tt.code {
			t.Fatalf("reason %q mapped to %s, want %s", tt.reason, code, tt.code)
		}
	}
}

func TestComputeDesiredStateErrorCode(t *testing.T) {
	if code, _ := computeDesiredStateErrorCode(errString("IP_POOL_EXHAUSTED")); code != "IP_POOL_EXHAUSTED" {
		t.Fatalf("expected IP_POOL_EXHAUSTED, got %s", code)
	}
	if code, _ := computeDesiredStateErrorCode(errString("PUBLIC_PORT_POOL_EXHAUSTED")); code != "PUBLIC_PORT_POOL_EXHAUSTED" {
		t.Fatalf("expected PUBLIC_PORT_POOL_EXHAUSTED, got %s", code)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
