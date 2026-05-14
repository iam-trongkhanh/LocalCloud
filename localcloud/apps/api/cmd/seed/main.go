package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"

	"golang.org/x/crypto/bcrypt"

	"localcloud/apps/api/internal/api"
)

func main() {
	cfg := api.LoadConfig()
	db, err := api.OpenDB(cfg.DatabaseURL)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	cost := cfg.BcryptCost
	if v := os.Getenv("BCRYPT_COST"); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil {
			cost = parsed
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("admin123"), cost)
	if err != nil {
		log.Fatal(err)
	}

	orgID, acctID, projID, envID, adminID := "org-demo", "acct-dev", "proj-default", "env-dev", "user-admin"
	mustExec(ctx, db, `insert into organizations (id,name) values ($1,'LocalCloud Demo Org') on conflict (id) do nothing`, orgID)
	mustExec(ctx, db, `insert into accounts (id,organization_id,name) values ($1,$2,'dev-account') on conflict (id) do nothing`, acctID, orgID)
	mustExec(ctx, db, `insert into projects (id,account_id,name) values ($1,$2,'default-project') on conflict (id) do nothing`, projID, acctID)
	mustExec(ctx, db, `insert into environments (id,project_id,name,region) values ($1,$2,'dev',$3) on conflict (id) do nothing`, envID, projID, cfg.DefaultRegion)
	mustExec(ctx, db, `insert into users (id,account_id,username,password_hash,status) values ($1,$2,'admin',$3,'ACTIVE') on conflict (account_id,username) do update set password_hash=excluded.password_hash,status='ACTIVE'`, adminID, acctID, string(hash))

	adminPolicy := map[string]any{"Version": "2026-05-13", "Statement": []map[string]any{{"Effect": "Allow", "Action": "*", "Resource": "*"}}}
	readOnlyActions := []string{"iam:ListUsers", "iam:GetUser", "iam:ListGroups", "iam:ListGroupUsers", "iam:ListPolicies", "iam:ListAccessKeys", "vpc:ListVpcs", "vpc:GetVpc", "vpc:ListSubnets", "vpc:GetSubnet", "vpc:ListRouteTables", "vpc:ListRoutes", "vpc:ListInternetGateways", "vpc:ListSecurityGroups", "vpc:GetSecurityGroup", "vpc:GetNetworkTopology", "iac:ListStacks", "iac:GetStack", "iac:ListStackResources", "iac:ListStackEvents", "resource:ListResources", "audit:ListEvents", "quota:GetQuota", "quota:GetUsage", "billing:GetCost", "provider:ListCapabilities", "reconcile:GetJob"}
	devNetworkActions := []string{"vpc:CreateVpc", "vpc:ListVpcs", "vpc:GetVpc", "vpc:CreateSubnet", "vpc:ListSubnets", "vpc:GetSubnet", "vpc:CreateRouteTable", "vpc:ListRouteTables", "vpc:CreateRoute", "vpc:DeleteRoute", "vpc:AssociateRouteTable", "vpc:DisassociateRouteTable", "vpc:CreateInternetGateway", "vpc:ListInternetGateways", "vpc:AttachInternetGateway", "vpc:DetachInternetGateway", "vpc:CreateSecurityGroup", "vpc:ListSecurityGroups", "vpc:GetSecurityGroup", "vpc:AuthorizeSecurityGroupRule", "vpc:RevokeSecurityGroupRule", "vpc:GetNetworkTopology", "iac:ListStacks", "iac:GetStack", "iac:ListStackResources", "iac:ListStackEvents", "iac:ValidateStack", "iac:PlanStack", "iac:ApplyStack", "iac:DestroyStack", "resource:ListResources", "audit:ListEvents", "quota:GetQuota", "quota:GetUsage", "billing:GetCost", "provider:ListCapabilities", "reconcile:GetJob"}
	insertPolicy(ctx, db, acctID, "policy-admin", "AdministratorAccess", adminPolicy)
	insertPolicy(ctx, db, acctID, "policy-readonly", "ReadOnlyAccess", policy(readOnlyActions))
	insertPolicy(ctx, db, acctID, "policy-devnetwork", "DevNetworkAccess", policy(devNetworkActions))
	mustExec(ctx, db, `insert into user_policies (user_id,policy_id) values ($1,'policy-admin') on conflict do nothing`, adminID)

	quotas := map[string]int{"vpc": 5, "subnet": 20, "route_table": 20, "route": 100, "internet_gateway": 5, "security_group": 50, "security_group_rule": 200, "iac_stack": 20}
	for rt, lim := range quotas {
		mustExec(ctx, db, `insert into quotas (id,account_id,project_id,environment_id,region,resource_type,quota_limit) values ($1,$2,$3,$4,$5,$6,$7) on conflict (project_id,environment_id,region,resource_type) do update set quota_limit=excluded.quota_limit`,
			"quota-"+rt, acctID, projID, envID, cfg.DefaultRegion, rt, lim)
	}

	providers := []struct {
		name     string
		services []string
	}{
		{"docker", []string{"Compute", "Registry"}},
		{"kubernetes", []string{"Compute", "Kubernetes", "Load Balancer"}},
		{"minio", []string{"Object Storage"}},
		{"prometheus", []string{"Monitoring", "Alarms"}},
		{"loki", []string{"Logs"}},
		{"alertmanager", []string{"Alarms"}},
		{"argocd", []string{"GitOps"}},
		{"jenkins", []string{"DevOps"}},
		{"local_registry", []string{"Registry"}},
	}
	for _, p := range providers {
		mustExec(ctx, db, `insert into provider_capabilities (name,enabled,healthy,reason,required_for_services) values ($1,false,false,'Not enabled in V1',$2) on conflict (name) do update set enabled=false,healthy=false,reason=excluded.reason,required_for_services=excluded.required_for_services`,
			p.name, "{"+join(p.services)+"}")
	}
	fmt.Println("seed complete: admin/admin123 (local development only)")
}

func mustExec(ctx context.Context, db *sql.DB, q string, args ...any) {
	if _, err := db.ExecContext(ctx, q, args...); err != nil {
		log.Fatalf("seed exec failed: %v\n%s", err, q)
	}
}

func insertPolicy(ctx context.Context, db *sql.DB, accountID, id, name string, doc map[string]any) {
	b, _ := json.Marshal(doc)
	mustExec(ctx, db, `insert into policies (id,account_id,name,document,status) values ($1,$2,$3,$4,'ACTIVE') on conflict (account_id,name) do update set document=excluded.document,status='ACTIVE'`, id, accountID, name, b)
}

func policy(actions []string) map[string]any {
	return map[string]any{"Version": "2026-05-13", "Statement": []map[string]any{{"Effect": "Allow", "Action": actions, "Resource": "*"}}}
}

func join(v []string) string {
	for i := range v {
		v[i] = `"` + v[i] + `"`
	}
	out := ""
	for i, s := range v {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}
