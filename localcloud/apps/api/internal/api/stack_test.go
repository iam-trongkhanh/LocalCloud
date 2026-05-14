package api

import "testing"

func TestParseStackTemplateRejectsSubnetOutsideVpc(t *testing.T) {
	_, err := parseStackTemplate(`
resources:
  - type: vpc
    name: dev-vpc
    cidr: 10.0.0.0/16
  - type: subnet
    name: public-a
    vpc: dev-vpc
    cidr: 10.1.1.0/24
    public: true
`)
	if err == nil {
		t.Fatal("expected subnet outside VPC CIDR to be rejected")
	}
}

func TestParseStackTemplateRejectsOverlappingSubnets(t *testing.T) {
	_, err := parseStackTemplate(`
resources:
  - type: vpc
    name: dev-vpc
    cidr: 10.0.0.0/16
  - type: subnet
    name: public-a
    vpc: dev-vpc
    cidr: 10.0.1.0/24
    public: true
  - type: subnet
    name: private-a
    vpc: dev-vpc
    cidr: 10.0.1.128/25
    public: false
`)
	if err == nil {
		t.Fatal("expected overlapping subnet CIDRs to be rejected")
	}
}

func TestStackCreateActionsIncludesNestedResourcePermissions(t *testing.T) {
	template, err := parseStackTemplate(validStackYAML())
	if err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	actions := stackCreateActions(template)
	for _, want := range []string{
		"vpc:CreateVpc",
		"vpc:CreateSubnet",
		"vpc:CreateInternetGateway",
		"vpc:AttachInternetGateway",
		"vpc:CreateRouteTable",
		"vpc:CreateRoute",
		"vpc:AssociateRouteTable",
		"vpc:CreateSecurityGroup",
		"vpc:AuthorizeSecurityGroupRule",
	} {
		if !hasString(actions, want) {
			t.Fatalf("expected action %s in %v", want, actions)
		}
	}
}

func TestStackQuotaImpactCountsSecurityGroupRules(t *testing.T) {
	template, err := parseStackTemplate(validStackYAML())
	if err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	impact := stackQuotaImpact(template)
	if impact["iac_stack"] != 1 {
		t.Fatalf("expected one stack, got %d", impact["iac_stack"])
	}
	if impact["security_group"] != 2 {
		t.Fatalf("expected two security groups, got %d", impact["security_group"])
	}
	if impact["security_group_rule"] != 2 {
		t.Fatalf("expected two security group rules, got %d", impact["security_group_rule"])
	}
}

func TestStackDestroyActionsRequireUnderlyingDeletes(t *testing.T) {
	actions := stackDestroyActions([]stackResourceRef{
		{ResourceType: "internet_gateway"},
		{ResourceType: "security_group_rule"},
		{ResourceType: "route_table_association"},
	})
	for _, want := range []string{"vpc:DetachInternetGateway", "vpc:DeleteInternetGateway", "vpc:RevokeSecurityGroupRule", "vpc:DisassociateRouteTable"} {
		if !hasString(actions, want) {
			t.Fatalf("expected action %s in %v", want, actions)
		}
	}
}

func hasString(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func validStackYAML() string {
	return `
resources:
  - type: vpc
    name: dev-vpc
    cidr: 10.0.0.0/16
  - type: subnet
    name: public-a
    vpc: dev-vpc
    cidr: 10.0.1.0/24
    public: true
  - type: internet_gateway
    name: dev-igw
    vpc: dev-vpc
  - type: route_table
    name: public-rt
    vpc: dev-vpc
  - type: route
    name: public-default-route
    routeTable: public-rt
    destination: 0.0.0.0/0
    targetType: internet_gateway
    target: dev-igw
  - type: route_table_association
    name: public-a-association
    subnet: public-a
    routeTable: public-rt
  - type: security_group
    name: frontend-sg
    vpc: dev-vpc
    inbound:
      - protocol: tcp
        fromPort: 80
        toPort: 80
        source: 0.0.0.0/0
  - type: security_group
    name: backend-sg
    vpc: dev-vpc
    inbound:
      - protocol: tcp
        fromPort: 8080
        toPort: 8080
        sourceSecurityGroup: frontend-sg
`
}
