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
	readOnlyActions := []string{"iam:ListUsers", "iam:GetUser", "iam:ListGroups", "iam:ListGroupUsers", "iam:ListPolicies", "iam:ListAccessKeys", "vpc:ListVpcs", "vpc:GetVpc", "vpc:ListSubnets", "vpc:GetSubnet", "vpc:ListRouteTables", "vpc:ListRoutes", "vpc:ListInternetGateways", "vpc:ListSecurityGroups", "vpc:GetSecurityGroup", "vpc:GetNetworkTopology", "compute:ListImages", "compute:ListInstanceTypes", "compute:ListWorkloadProfiles", "compute:ListInstances", "compute:GetInstance", "compute:GetInstanceLogs", "compute:GetInstanceStats", "compute:ListInstanceEvents", "iac:ListStacks", "iac:GetStack", "iac:ListStackResources", "iac:ListStackEvents", "resource:ListResources", "audit:ListEvents", "quota:GetQuota", "quota:GetUsage", "billing:GetCost", "provider:ListCapabilities", "reconcile:GetJob"}
	devNetworkActions := []string{"vpc:CreateVpc", "vpc:ListVpcs", "vpc:GetVpc", "vpc:CreateSubnet", "vpc:ListSubnets", "vpc:GetSubnet", "vpc:CreateRouteTable", "vpc:ListRouteTables", "vpc:CreateRoute", "vpc:DeleteRoute", "vpc:AssociateRouteTable", "vpc:DisassociateRouteTable", "vpc:CreateInternetGateway", "vpc:ListInternetGateways", "vpc:AttachInternetGateway", "vpc:DetachInternetGateway", "vpc:CreateSecurityGroup", "vpc:ListSecurityGroups", "vpc:GetSecurityGroup", "vpc:AuthorizeSecurityGroupRule", "vpc:RevokeSecurityGroupRule", "vpc:GetNetworkTopology", "iac:ListStacks", "iac:GetStack", "iac:ListStackResources", "iac:ListStackEvents", "iac:ValidateStack", "iac:PlanStack", "iac:ApplyStack", "iac:DestroyStack", "resource:ListResources", "audit:ListEvents", "quota:GetQuota", "quota:GetUsage", "billing:GetCost", "provider:ListCapabilities", "reconcile:GetJob"}
	computeDevActions := []string{"compute:ListImages", "compute:ListInstanceTypes", "compute:ListWorkloadProfiles", "compute:ListInstances", "compute:LaunchInstance", "compute:GetInstance", "compute:StartInstance", "compute:StopInstance", "compute:RestartInstance", "compute:SyncInstance", "compute:TerminateInstance", "compute:GetInstanceLogs", "compute:GetInstanceStats", "compute:ListInstanceEvents", "vpc:ListVpcs", "vpc:GetVpc", "vpc:ListSubnets", "vpc:GetSubnet", "vpc:ListSecurityGroups", "vpc:GetSecurityGroup", "resource:ListResources", "audit:ListEvents", "quota:GetQuota", "quota:GetUsage", "billing:GetCost", "provider:ListCapabilities", "reconcile:GetJob"}
	insertPolicy(ctx, db, acctID, "policy-admin", "AdministratorAccess", adminPolicy)
	insertPolicy(ctx, db, acctID, "policy-readonly", "ReadOnlyAccess", policy(readOnlyActions))
	insertPolicy(ctx, db, acctID, "policy-devnetwork", "DevNetworkAccess", policy(devNetworkActions))
	insertPolicy(ctx, db, acctID, "policy-compute-developer", "ComputeDeveloperAccess", policy(computeDevActions))
	mustExec(ctx, db, `insert into user_policies (user_id,policy_id) values ($1,'policy-admin') on conflict do nothing`, adminID)

	quotas := map[string]int{"vpc": 5, "subnet": 20, "route_table": 20, "route": 100, "internet_gateway": 5, "security_group": 50, "security_group_rule": 200, "iac_stack": 20, "instance": 12, "compute_vcpu": cfg.ComputeCPUQuotaDefault, "compute_memory_mb": cfg.ComputeMemoryMBQuotaDefault, "compute_max_single_instance_memory_mb": cfg.ComputeMaxSingleMemoryMB, "compute_max_single_instance_cpu": cfg.ComputeMaxSingleCPU, "public_endpoint": cfg.PublicEndpointQuotaDefault}
	for rt, lim := range quotas {
		mustExec(ctx, db, `insert into quotas (id,account_id,project_id,environment_id,region,resource_type,quota_limit) values ($1,$2,$3,$4,$5,$6,$7) on conflict (project_id,environment_id,region,resource_type) do update set quota_limit=excluded.quota_limit`,
			"quota-"+rt, acctID, projID, envID, cfg.DefaultRegion, rt, lim)
	}

	seedInstanceTypes(ctx, db)
	seedComputeImages(ctx, db)
	seedWorkloadProfiles(ctx, db)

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
		enabled := p.name == "docker" && cfg.DockerProviderEnabled
		reason := "Planned for a later phase"
		if p.name == "docker" {
			if enabled {
				reason = "Docker provider configured; health is checked dynamically"
			} else {
				reason = "Docker provider disabled by configuration"
			}
		}
		if p.name == "kubernetes" && !cfg.KubernetesProviderEnabled {
			reason = "Kubernetes Phase 3B is planned and disabled in Phase 3A"
		}
		mustExec(ctx, db, `insert into provider_capabilities (name,enabled,healthy,reason,required_for_services) values ($1,$2,false,$3,$4) on conflict (name) do update set enabled=excluded.enabled,healthy=false,reason=excluded.reason,required_for_services=excluded.required_for_services`,
			p.name, enabled, reason, "{"+join(p.services)+"}")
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

func seedInstanceTypes(ctx context.Context, db *sql.DB) {
	rows := []struct {
		id, name, recommendedFor, warning, desc string
		vcpu                                    float64
		mem                                     int
		cost                                    float64
	}{
		{"lc.nano", "LC Nano", "tiny demos only", "", "Tiny web demos and smoke tests", 0.25, 256, 0.05},
		{"lc.micro", "LC Micro", "whoami, busybox, tiny services", "", "Small single-process demos", 0.5, 512, 0.10},
		{"lc.small", "LC Small", "small backend services or Redis dev", "", "Small local service", 1, 1024, 0.20},
		{"lc.medium", "LC Medium", "medium backend services", "", "Medium local service", 2, 2048, 0.50},
		{"lc.large", "LC Large", "Jenkins small controller, PostgreSQL dev, small SonarQube experiments", "", "Large local lab workload", 2, 4096, 1.00},
		{"lc.xlarge", "LC XLarge", "Jenkins with plugins, heavier CI controller, GitLab/SonarQube experiments", "This instance type may require increasing Docker Desktop memory allocation.", "Heavy local lab workload", 4, 8192, 2.00},
		{"lc.2xlarge", "LC 2XLarge", "heavy local DevOps lab workloads only", "This instance type may require increasing Docker Desktop memory allocation.", "Largest Phase 3A workload size", 6, 12288, 3.50},
	}
	for _, r := range rows {
		mustExec(ctx, db, `insert into instance_types (id,name,family,vcpu,memory_mb,fake_monthly_cost,recommended_for,warning,description,enabled) values ($1,$2,'general',$3,$4,$5,$6,nullif($7,''),$8,true) on conflict (id) do update set name=excluded.name,family=excluded.family,vcpu=excluded.vcpu,memory_mb=excluded.memory_mb,fake_monthly_cost=excluded.fake_monthly_cost,recommended_for=excluded.recommended_for,warning=excluded.warning,description=excluded.description,enabled=true,updated_at=now()`,
			r.id, r.name, r.vcpu, r.mem, r.cost, r.recommendedFor, r.warning, r.desc)
	}
}

func seedComputeImages(ctx context.Context, db *sql.DB) {
	rows := []struct {
		id, name, tag, fullRef, category, desc, minType, recType, warning string
		port                                                              *int
		persistent                                                        bool
		requiredEnv                                                       map[string]any
	}{
		{"img-nginx-alpine", "nginx", "alpine", "nginx:alpine", "web", "Lightweight HTTP server", "lc.nano", "lc.micro", "", intPtr(80), false, nil},
		{"img-traefik-whoami", "traefik/whoami", "", "traefik/whoami", "web", "Tiny HTTP echo service", "lc.nano", "lc.micro", "", intPtr(80), false, nil},
		{"img-redis-alpine", "redis", "alpine", "redis:alpine", "cache", "Redis cache for local practice", "lc.small", "lc.medium", "", intPtr(6379), false, nil},
		{"img-busybox-latest", "busybox", "latest", "busybox:latest", "utility", "Tiny Linux utility image for learning", "lc.nano", "lc.micro", "", nil, false, nil},
		{"img-alpine-latest", "alpine", "latest", "alpine:latest", "utility", "Small Linux base image for learning", "lc.nano", "lc.micro", "", nil, false, nil},
		{"img-jenkins-lts-jdk21", "jenkins/jenkins", "lts-jdk21", "jenkins/jenkins:lts-jdk21", "devops", "Jenkins controller for local CI practice", "lc.large", "lc.xlarge", "Jenkins is a memory-heavy CI controller. lc.large is the minimum for a small local lab; lc.xlarge is recommended if you install plugins or run builds. Persistent volumes are planned for a later phase.", intPtr(8080), true, nil},
		{"img-sonarqube-community", "sonarqube", "community", "sonarqube:community", "devops", "SonarQube local code quality lab", "lc.xlarge", "lc.2xlarge", "SonarQube is memory-heavy and may need tuning. Persistent volumes are planned for a later phase.", intPtr(9000), true, nil},
		{"img-registry-2", "registry", "2", "registry:2", "devops", "Local registry workload practice", "lc.medium", "lc.large", "Registry storage persistence is planned for a later phase.", intPtr(5000), true, nil},
		{"img-postgres-16-alpine", "postgres", "16-alpine", "postgres:16-alpine", "database", "PostgreSQL dev database container", "lc.large", "lc.xlarge", "Persistent volumes are planned for a later phase. Data may be lost if container is removed.", intPtr(5432), true, map[string]any{"required": []string{"POSTGRES_PASSWORD"}}},
		{"img-mysql-8", "mysql", "8", "mysql:8", "database", "MySQL dev database container", "lc.large", "lc.xlarge", "Persistent volumes are planned for a later phase. Data may be lost if container is removed.", intPtr(3306), true, map[string]any{"anyOf": []string{"MYSQL_ROOT_PASSWORD", "MYSQL_ALLOW_EMPTY_PASSWORD"}}},
		{"img-gitea-latest", "gitea/gitea", "latest", "gitea/gitea:latest", "devops", "Gitea local Git service practice", "lc.medium", "lc.large", "Persistent volumes are planned for a later phase.", intPtr(3000), true, nil},
	}
	for _, r := range rows {
		mustExec(ctx, db, `insert into compute_images (id,name,tag,full_ref,category,description,default_port,minimum_instance_type,recommended_instance_type,requires_persistent_volume,required_env,warning,enabled) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,nullif($12,''),true) on conflict (id) do update set name=excluded.name,tag=excluded.tag,full_ref=excluded.full_ref,category=excluded.category,description=excluded.description,default_port=excluded.default_port,minimum_instance_type=excluded.minimum_instance_type,recommended_instance_type=excluded.recommended_instance_type,requires_persistent_volume=excluded.requires_persistent_volume,required_env=excluded.required_env,warning=excluded.warning,enabled=true,updated_at=now()`,
			r.id, r.name, r.tag, r.fullRef, r.category, r.desc, nullableInt(r.port), r.minType, r.recType, r.persistent, jsonb(r.requiredEnv), r.warning)
	}
}

func seedWorkloadProfiles(ctx context.Context, db *sql.DB) {
	rows := []struct {
		id, name, desc string
		types          []string
		examples       []string
	}{
		{"light-web", "Light web", "Tiny HTTP demos and edge proxies", []string{"lc.nano", "lc.micro"}, []string{"nginx", "traefik/whoami"}},
		{"small-service", "Small service", "Small APIs, workers, and cache services", []string{"lc.small", "lc.medium"}, []string{"small API", "Redis dev", "worker service"}},
		{"devops-server", "DevOps server", "Controller-style DevOps tools", []string{"lc.large", "lc.xlarge"}, []string{"Jenkins controller", "small SonarQube", "small registry"}},
		{"heavy-devops", "Heavy DevOps", "Heavier local lab workloads", []string{"lc.xlarge", "lc.2xlarge"}, []string{"Jenkins with plugins", "GitLab experiment", "heavier SonarQube"}},
		{"database-dev", "Database dev", "Stateful database experiments without persistent volumes", []string{"lc.large", "lc.xlarge"}, []string{"PostgreSQL dev database", "MySQL dev database"}},
	}
	for _, r := range rows {
		mustExec(ctx, db, `insert into workload_profiles (id,name,description,recommended_instance_types,examples) values ($1,$2,$3,$4,$5) on conflict (id) do update set name=excluded.name,description=excluded.description,recommended_instance_types=excluded.recommended_instance_types,examples=excluded.examples,updated_at=now()`,
			r.id, r.name, r.desc, jsonb(r.types), jsonb(r.examples))
	}
}

func intPtr(v int) *int {
	return &v
}

func nullableInt(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func jsonb(v any) string {
	if v == nil {
		return "{}"
	}
	b, _ := json.Marshal(v)
	return string(b)
}
