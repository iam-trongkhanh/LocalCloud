package iam

import "testing"

func testPolicy(effect string, actions ...string) NamedPolicy {
	return NamedPolicy{
		ID:   "policy-test",
		Name: "test",
		Document: Policy{
			Version: "2026-05-13",
			Statement: []Statement{{
				Effect:   effect,
				Action:   actions,
				Resource: []string{"*"},
			}},
		},
	}
}

func TestEvaluateDefaultDeny(t *testing.T) {
	got := Evaluate(nil, "vpc:CreateVpc", "*")
	if got.Decision != DenyDefault {
		t.Fatalf("expected default deny, got %s", got.Decision)
	}
}

func TestEvaluateAllow(t *testing.T) {
	got := Evaluate([]NamedPolicy{testPolicy("Allow", "vpc:CreateVpc")}, "vpc:CreateVpc", "*")
	if got.Decision != Allow {
		t.Fatalf("expected allow, got %s", got.Decision)
	}
}

func TestExplicitDenyOverridesAllow(t *testing.T) {
	got := Evaluate([]NamedPolicy{
		testPolicy("Allow", "vpc:*"),
		testPolicy("Deny", "vpc:DeleteVpc"),
	}, "vpc:DeleteVpc", "*")
	if got.Decision != DenyExplicit {
		t.Fatalf("expected explicit deny, got %s", got.Decision)
	}
}

func TestWildcardAction(t *testing.T) {
	got := Evaluate([]NamedPolicy{testPolicy("Allow", "vpc:*")}, "vpc:CreateSubnet", "*")
	if got.Decision != Allow {
		t.Fatalf("expected wildcard allow, got %s", got.Decision)
	}
}

func TestWildcardResource(t *testing.T) {
	p := NamedPolicy{ID: "p", Name: "p", Document: Policy{Version: "2026-05-13", Statement: []Statement{{Effect: "Allow", Action: []string{"vpc:GetVpc"}, Resource: []string{"vpc-*"}}}}}
	got := Evaluate([]NamedPolicy{p}, "vpc:GetVpc", "vpc-abc")
	if got.Decision != Allow {
		t.Fatalf("expected resource wildcard allow, got %s", got.Decision)
	}
}

func TestValidateInvalid(t *testing.T) {
	err := Validate(Policy{Version: "2026-05-13", Statement: []Statement{{Effect: "Maybe", Action: []string{"*"}, Resource: []string{"*"}}}})
	if err == nil {
		t.Fatal("expected invalid policy")
	}
}
