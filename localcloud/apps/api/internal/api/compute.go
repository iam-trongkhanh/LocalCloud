package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	dockertypes "github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"github.com/go-chi/chi/v5"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	InstanceRunning          = "RUNNING"
	InstanceStopped          = "STOPPED"
	InstanceRestarting       = "RESTARTING"
	InstanceTerminating      = "TERMINATING"
	InstanceTerminated       = "TERMINATED"
	RuntimeRunning           = "running"
	RuntimeStopped           = "stopped"
	RuntimeMissing           = "missing"
	RuntimeUnknown           = "unknown"
	ReadinessUnknown         = "unknown"
	ReadinessStarting        = "starting"
	ReadinessReady           = "ready"
	ReadinessNotReady        = "not_ready"
	AllocationReserved       = "RESERVED"
	AllocationActive         = "ACTIVE"
	AllocationReleased       = "RELEASED"
	DockerProviderName       = "docker"
	maxLogBytes              = 1024 * 1024
	defaultInstanceLogsTail  = 100
	maxInstanceLogsTail      = 1000
	localcloudContainerLabel = "localcloud.managed"
)

type dockerCapabilityStatus struct {
	Enabled bool
	Healthy bool
	Version string
	Reason  string
}

type computeImage struct {
	ID                       string
	Name                     string
	Tag                      string
	FullRef                  string
	Category                 string
	Description              string
	DefaultPort              sql.NullInt64
	MinimumInstanceType      string
	RecommendedInstanceType  string
	RequiresPersistentVolume bool
	RequiredEnv              json.RawMessage
	Warning                  sql.NullString
	Enabled                  bool
}

type instanceType struct {
	ID              string
	Name            string
	Family          string
	VCPU            float64
	MemoryMB        int
	FakeMonthlyCost float64
	RecommendedFor  string
	Warning         sql.NullString
	Description     string
	Enabled         bool
}

type launchInstanceRequest struct {
	Name             string            `json:"name"`
	ImageID          string            `json:"imageId"`
	Image            string            `json:"image"`
	InstanceType     string            `json:"instanceType"`
	VpcID            string            `json:"vpcId"`
	SubnetID         string            `json:"subnetId"`
	SecurityGroupIDs []string          `json:"securityGroupIds"`
	PublicEndpoint   publicEndpointReq `json:"publicEndpoint"`
	Env              map[string]string `json:"env"`
	Command          []string          `json:"command"`
	Tags             map[string]string `json:"tags"`
}

type publicEndpointReq struct {
	Enabled       bool   `json:"enabled"`
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol"`
}

type providerBinding struct {
	ProviderResourceID   string
	ProviderResourceName string
}

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func (s *Server) dockerCapability(ctx context.Context) dockerCapabilityStatus {
	if !s.cfg.DockerProviderEnabled {
		return dockerCapabilityStatus{Enabled: false, Healthy: false, Reason: "Docker provider disabled by configuration"}
	}
	cli, err := s.newDockerClient()
	if err != nil {
		return dockerCapabilityStatus{Enabled: true, Healthy: false, Reason: "Docker client initialization failed: " + safeProviderError(err)}
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	ping, err := cli.Ping(ctx)
	if err != nil {
		return dockerCapabilityStatus{Enabled: true, Healthy: false, Reason: "Docker daemon unavailable or socket not mounted"}
	}
	return dockerCapabilityStatus{Enabled: true, Healthy: true, Version: ping.APIVersion, Reason: "Docker daemon reachable"}
}

func (s *Server) newDockerClient() (*client.Client, error) {
	if !s.cfg.DockerProviderEnabled {
		return nil, errors.New("Docker provider disabled")
	}
	host := s.cfg.DockerHost
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	return client.NewClientWithOpts(client.WithHost(host), client.WithAPIVersionNegotiation())
}

func (s *Server) requireDocker(ctx context.Context) (*client.Client, error) {
	cap := s.dockerCapability(ctx)
	if !cap.Enabled || !cap.Healthy {
		return nil, errors.New(cap.Reason)
	}
	return s.newDockerClient()
}

func safeProviderError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if len(msg) > 240 {
		msg = msg[:240]
	}
	return msg
}

func (s *Server) listComputeImages(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,tag,full_ref,category,description,default_port,minimum_instance_type,recommended_instance_type,requires_persistent_volume,coalesce(required_env,'{}'::jsonb),warning,enabled from compute_images order by category,name,tag`)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list compute images", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		img, err := scanComputeImage(rows)
		if err != nil {
			s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to scan compute image", nil)
			return
		}
		items = append(items, imageMap(img))
	}
	_ = s.audit(r.Context(), a, "compute:ListImages", "compute", "compute_image", "", "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"count": len(items)})
	list(w, r, items, len(items))
}

func (s *Server) listInstanceTypes(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,family,vcpu::float8,memory_mb,fake_monthly_cost::float8,recommended_for,warning,description,enabled from instance_types order by memory_mb,vcpu`)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list instance types", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		it, err := scanInstanceType(rows)
		if err != nil {
			s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to scan instance type", nil)
			return
		}
		items = append(items, instanceTypeMap(it))
	}
	_ = s.audit(r.Context(), a, "compute:ListInstanceTypes", "compute", "instance_type", "", "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"count": len(items)})
	list(w, r, items, len(items))
}

func (s *Server) listWorkloadProfiles(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,description,recommended_instance_types,examples from workload_profiles order by id`)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list workload profiles", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, desc string
		var rec, examples json.RawMessage
		_ = rows.Scan(&id, &name, &desc, &rec, &examples)
		items = append(items, map[string]any{"id": id, "name": name, "description": desc, "recommendedInstanceTypes": rawJSON(rec), "examples": rawJSON(examples)})
	}
	_ = s.audit(r.Context(), a, "compute:ListWorkloadProfiles", "compute", "workload_profile", "", "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"count": len(items)})
	list(w, r, items, len(items))
}

func scanComputeImage(scanner interface{ Scan(...any) error }) (computeImage, error) {
	var img computeImage
	err := scanner.Scan(&img.ID, &img.Name, &img.Tag, &img.FullRef, &img.Category, &img.Description, &img.DefaultPort, &img.MinimumInstanceType, &img.RecommendedInstanceType, &img.RequiresPersistentVolume, &img.RequiredEnv, &img.Warning, &img.Enabled)
	return img, err
}

func scanInstanceType(scanner interface{ Scan(...any) error }) (instanceType, error) {
	var it instanceType
	err := scanner.Scan(&it.ID, &it.Name, &it.Family, &it.VCPU, &it.MemoryMB, &it.FakeMonthlyCost, &it.RecommendedFor, &it.Warning, &it.Description, &it.Enabled)
	return it, err
}

func imageMap(img computeImage) map[string]any {
	return map[string]any{
		"id": img.ID, "imageId": img.ID, "name": img.Name, "tag": img.Tag, "fullRef": img.FullRef,
		"category": img.Category, "description": img.Description, "defaultPort": intOrNil(img.DefaultPort),
		"minimumInstanceType": img.MinimumInstanceType, "recommendedInstanceType": img.RecommendedInstanceType,
		"requiresPersistentVolume": img.RequiresPersistentVolume, "requiredEnv": rawJSON(img.RequiredEnv),
		"warning": stringOrNil(img.Warning), "enabled": img.Enabled,
	}
}

func instanceTypeMap(it instanceType) map[string]any {
	return map[string]any{
		"id": it.ID, "name": it.Name, "family": it.Family, "vcpu": it.VCPU, "memoryMb": it.MemoryMB,
		"fakeMonthlyCost": it.FakeMonthlyCost, "recommendedFor": it.RecommendedFor,
		"warning": stringOrNil(it.Warning), "description": it.Description, "enabled": it.Enabled,
	}
}

func (s *Server) lookupComputeImage(ctx context.Context, imageIDOrRef string) (computeImage, error) {
	row := s.db.QueryRowContext(ctx, `select id,name,tag,full_ref,category,description,default_port,minimum_instance_type,recommended_instance_type,requires_persistent_volume,coalesce(required_env,'{}'::jsonb),warning,enabled from compute_images where id=$1 or full_ref=$1`, imageIDOrRef)
	return scanComputeImage(row)
}

func (s *Server) lookupInstanceType(ctx context.Context, id string) (instanceType, error) {
	row := s.db.QueryRowContext(ctx, `select id,name,family,vcpu::float8,memory_mb,fake_monthly_cost::float8,recommended_for,warning,description,enabled from instance_types where id=$1`, id)
	return scanInstanceType(row)
}

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	limit, offset := limitOffset(r)
	args := []any{a.ProjectID, a.EnvironmentID, a.Region}
	where := `where i.project_id=$1 and i.environment_id=$2 and i.region=$3 and i.deleted_at is null`
	filters := map[string]string{"status": "i.status", "runtime_status": "i.runtime_status", "readiness_status": "i.readiness_status", "vpc_id": "i.vpc_id", "subnet_id": "i.subnet_id"}
	for q, col := range filters {
		if v := r.URL.Query().Get(q); v != "" {
			args = append(args, v)
			where += fmt.Sprintf(" and %s=$%d", col, len(args))
		}
	}
	if imageRef := r.URL.Query().Get("image"); imageRef != "" {
		args = append(args, imageRef)
		where += fmt.Sprintf(" and i.image_ref=$%d", len(args))
	}
	if tag := r.URL.Query().Get("tag"); tag != "" {
		args = append(args, tag)
		where += fmt.Sprintf(" and exists (select 1 from compute_images ci where ci.id=i.image_id and ci.tag=$%d)", len(args))
	}
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(r.Context(), `select i.id,i.name,i.image_ref,i.instance_type,i.vcpu::float8,i.memory_mb,i.vpc_id,i.subnet_id,i.private_ip,i.status,i.runtime_status,i.readiness_status,i.created_at,coalesce(e.url,''),coalesce(e.host_port,0)
from instances i
left join instance_public_endpoints e on e.instance_id=i.id and e.deleted_at is null and e.status in ('RESERVED','ACTIVE')
`+where+` order by i.created_at desc limit $`+strconv.Itoa(len(args)-1)+` offset $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list instances", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, imageRef, typ, vpc, subnet, ip, status, runtime, readiness, url string
		var vcpu float64
		var mem, hostPort int
		var created time.Time
		_ = rows.Scan(&id, &name, &imageRef, &typ, &vcpu, &mem, &vpc, &subnet, &ip, &status, &runtime, &readiness, &created, &url, &hostPort)
		items = append(items, map[string]any{"id": id, "name": name, "imageRef": imageRef, "instanceType": typ, "vcpu": vcpu, "memoryMb": mem, "vpcId": vpc, "subnetId": subnet, "localcloudPrivateIp": ip, "privateIp": ip, "status": status, "runtimeStatus": runtime, "readinessStatus": readiness, "publicEndpoint": url, "hostPort": hostPort, "createdAt": created})
	}
	_ = s.audit(r.Context(), a, "compute:ListInstances", "compute", "instance", "", "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"count": len(items)})
	list(w, r, items, len(items))
}

func (s *Server) launchInstance(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	body, ok := decode[launchInstanceRequest](w, r, s)
	if !ok {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.ImageID == "" {
		body.ImageID = body.Image
	}
	body.PublicEndpoint.Protocol = strings.ToLower(strings.TrimSpace(body.PublicEndpoint.Protocol))
	if body.PublicEndpoint.Protocol == "" {
		body.PublicEndpoint.Protocol = "http"
	}
	if err := s.validateDockerAvailable(r.Context()); err != nil {
		_ = s.audit(r.Context(), a, "compute:LaunchInstance", "compute", "instance", "", "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusServiceUnavailable, "PROVIDER_UNAVAILABLE", "Docker provider is unavailable", map[string]any{"reason": err.Error()})
		return
	}
	img, it, subnetInfo, warnings, err := s.validateLaunchRequest(r.Context(), a, body)
	if err != nil {
		s.validationAudit(r, "compute:LaunchInstance", "compute", "instance", "", err.Error())
		code, status := computeValidationCode(err)
		s.fail(w, r, status, code, err.Error(), nil)
		return
	}
	if err := s.checkComputeLaunchQuota(r.Context(), a, it, body.PublicEndpoint.Enabled); err != nil {
		_ = s.audit(r.Context(), a, "compute:LaunchInstance", "compute", "instance", "", "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	id := newID("i")
	privateIP, endpoint, jobID, err := s.createInstanceDesiredState(r, a, id, body, img, it, subnetInfo.CIDR, warnings)
	if err != nil {
		code, status := computeDesiredStateErrorCode(err)
		_ = s.audit(r.Context(), a, "compute:LaunchInstance", "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, status, code, err.Error(), nil)
		return
	}
	_ = privateIP
	s.reconcileJob(r.Context(), jobID)
	if failed, lastErr := s.reconcileJobFailed(r.Context(), jobID); failed {
		code, status := providerFailureCode(lastErr)
		_ = s.audit(r.Context(), a, "compute:LaunchInstance", "compute", "instance", id, "FAILED", lastErr, r.RemoteAddr, requestID(r), map[string]any{"reconcileJobId": jobID})
		s.fail(w, r, status, code, lastErr, map[string]any{"jobId": jobID})
		return
	}
	inst, _ := s.instanceDetail(r.Context(), a, id)
	success(w, r, map[string]any{"instance": inst, "warnings": warnings, "publicEndpoint": endpoint, "reconcileJobId": jobID})
}

type subnetLaunchInfo struct {
	CIDR        string
	Public      bool
	PublicReady bool
}

func (s *Server) validateLaunchRequest(ctx context.Context, a *Actor, body launchInstanceRequest) (computeImage, instanceType, subnetLaunchInfo, []string, error) {
	var zeroImg computeImage
	var zeroType instanceType
	var subnetInfo subnetLaunchInfo
	if body.Name == "" || body.ImageID == "" || body.InstanceType == "" || body.VpcID == "" || body.SubnetID == "" || len(body.SecurityGroupIDs) == 0 {
		return zeroImg, zeroType, subnetInfo, nil, errors.New("name, image, instanceType, vpcId, subnetId, and securityGroupIds are required")
	}
	if len(body.Command) > 0 && !s.cfg.AllowCommandOverride {
		return zeroImg, zeroType, subnetInfo, nil, errors.New("command override is disabled")
	}
	for key := range body.Env {
		if !envKeyPattern.MatchString(key) {
			return zeroImg, zeroType, subnetInfo, nil, fmt.Errorf("invalid env key %s", key)
		}
	}
	img, err := s.lookupComputeImage(ctx, body.ImageID)
	if err != nil || !img.Enabled {
		return zeroImg, zeroType, subnetInfo, nil, errors.New("image is not enabled or does not exist")
	}
	it, err := s.lookupInstanceType(ctx, body.InstanceType)
	if err != nil || !it.Enabled {
		return zeroImg, zeroType, subnetInfo, nil, errors.New("instance type is not enabled or does not exist")
	}
	minType, _ := s.lookupInstanceType(ctx, img.MinimumInstanceType)
	recType, _ := s.lookupInstanceType(ctx, img.RecommendedInstanceType)
	if !instanceTypeAtLeast(it, minType) {
		return zeroImg, zeroType, subnetInfo, nil, fmt.Errorf("%s requires at least %s", img.FullRef, img.MinimumInstanceType)
	}
	var warnings []string
	if !instanceTypeAtLeast(it, recType) {
		warnings = append(warnings, fmt.Sprintf("%s is below the recommended instance type %s", it.ID, img.RecommendedInstanceType))
	}
	if img.RequiresPersistentVolume {
		warnings = append(warnings, "This image normally requires persistent storage. Phase 3A does not implement persistent volumes yet. Data may be lost when the instance is terminated.")
	}
	if img.Warning.Valid {
		warnings = append(warnings, img.Warning.String)
	}
	if it.Warning.Valid {
		warnings = append(warnings, it.Warning.String)
	}
	if strings.HasSuffix(img.Tag, "latest") {
		warnings = append(warnings, "This image uses :latest for learning only; the tag may change over time.")
	}
	if err := validateRequiredEnv(img.RequiredEnv, body.Env); err != nil {
		return zeroImg, zeroType, subnetInfo, nil, err
	}
	if it.MemoryMB > s.quotaLimit(ctx, a, "compute_max_single_instance_memory_mb", s.cfg.ComputeMaxSingleMemoryMB) {
		return zeroImg, zeroType, subnetInfo, nil, fmt.Errorf("instance memory exceeds max single instance memory quota")
	}
	if it.VCPU > float64(s.quotaLimit(ctx, a, "compute_max_single_instance_cpu", s.cfg.ComputeMaxSingleCPU)) {
		return zeroImg, zeroType, subnetInfo, nil, fmt.Errorf("instance CPU exceeds max single instance CPU quota")
	}
	var subnetVpc string
	if err := s.db.QueryRowContext(ctx, `select vpc_id,cidr,public,public_ready from subnets where id=$1 and project_id=$2 and deleted_at is null`, body.SubnetID, a.ProjectID).Scan(&subnetVpc, &subnetInfo.CIDR, &subnetInfo.Public, &subnetInfo.PublicReady); err != nil {
		return zeroImg, zeroType, subnetInfo, nil, errors.New("subnet not found")
	}
	if subnetVpc != body.VpcID {
		return zeroImg, zeroType, subnetInfo, nil, errors.New("subnet does not belong to VPC")
	}
	for _, sg := range body.SecurityGroupIDs {
		var sgVpc string
		if err := s.db.QueryRowContext(ctx, `select vpc_id from security_groups where id=$1 and project_id=$2 and deleted_at is null`, sg, a.ProjectID).Scan(&sgVpc); err != nil {
			return zeroImg, zeroType, subnetInfo, nil, fmt.Errorf("security group %s not found", sg)
		}
		if sgVpc != body.VpcID {
			return zeroImg, zeroType, subnetInfo, nil, fmt.Errorf("security group %s does not belong to VPC", sg)
		}
	}
	if body.PublicEndpoint.Enabled {
		if body.PublicEndpoint.ContainerPort < 1 || body.PublicEndpoint.ContainerPort > 65535 {
			return zeroImg, zeroType, subnetInfo, nil, errors.New("container port must be between 1 and 65535")
		}
		if !subnetInfo.Public || !subnetInfo.PublicReady {
			return zeroImg, zeroType, subnetInfo, nil, errors.New("public endpoint requires a public subnet with public_ready=true")
		}
		if !s.securityGroupsAllowPort(ctx, body.SecurityGroupIDs, body.PublicEndpoint.ContainerPort) {
			return zeroImg, zeroType, subnetInfo, nil, errors.New("public endpoint requires an inbound security group rule allowing the container port")
		}
	}
	return img, it, subnetInfo, warnings, nil
}

func computeValidationCode(err error) (string, int) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "public endpoint requires"):
		return "VALIDATION_ERROR", http.StatusBadRequest
	case strings.Contains(msg, "IP_POOL_EXHAUSTED"):
		return "IP_POOL_EXHAUSTED", http.StatusConflict
	case strings.Contains(msg, "PUBLIC_PORT_POOL_EXHAUSTED"):
		return "PUBLIC_PORT_POOL_EXHAUSTED", http.StatusConflict
	default:
		return "VALIDATION_ERROR", http.StatusBadRequest
	}
}

func computeDesiredStateErrorCode(err error) (string, int) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "IP_POOL_EXHAUSTED"):
		return "IP_POOL_EXHAUSTED", http.StatusConflict
	case strings.Contains(msg, "PUBLIC_PORT_POOL_EXHAUSTED"):
		return "PUBLIC_PORT_POOL_EXHAUSTED", http.StatusConflict
	default:
		return "CONFLICT", http.StatusConflict
	}
}

func validateRequiredEnv(raw json.RawMessage, env map[string]string) error {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil
	}
	var spec struct {
		Required []string `json:"required"`
		AnyOf    []string `json:"anyOf"`
	}
	_ = json.Unmarshal(raw, &spec)
	for _, key := range spec.Required {
		if _, ok := env[key]; !ok {
			return fmt.Errorf("required env %s is missing", key)
		}
	}
	if len(spec.AnyOf) > 0 {
		for _, key := range spec.AnyOf {
			if v, ok := env[key]; ok && v != "" {
				if key == "MYSQL_ALLOW_EMPTY_PASSWORD" && !strings.EqualFold(v, "yes") {
					continue
				}
				return nil
			}
		}
		return fmt.Errorf("one of required env values is missing: %s", strings.Join(spec.AnyOf, ", "))
	}
	return nil
}

func instanceTypeAtLeast(selected, minimum instanceType) bool {
	return selected.VCPU >= minimum.VCPU && selected.MemoryMB >= minimum.MemoryMB
}

func (s *Server) validateDockerAvailable(ctx context.Context) error {
	cap := s.dockerCapability(ctx)
	if !cap.Enabled || !cap.Healthy {
		return errors.New(cap.Reason)
	}
	return nil
}

func (s *Server) securityGroupsAllowPort(ctx context.Context, sgIDs []string, port int) bool {
	if len(sgIDs) == 0 {
		return false
	}
	args := []any{port}
	placeholders := make([]string, len(sgIDs))
	for i, id := range sgIDs {
		args = append(args, id)
		placeholders[i] = fmt.Sprintf("$%d", len(args))
	}
	q := fmt.Sprintf(`select 1 from security_group_rules where security_group_id in (%s) and deleted_at is null and status <> 'DELETED' and direction='inbound' and protocol in ('tcp','all') and coalesce(from_port,0) <= $1 and coalesce(to_port,65535) >= $1 and source_cidr='0.0.0.0/0' limit 1`, strings.Join(placeholders, ","))
	return s.existsAny(ctx, q, args...)
}

func (s *Server) createInstanceDesiredState(r *http.Request, a *Actor, id string, body launchInstanceRequest, img computeImage, it instanceType, subnetCIDR string, warnings []string) (string, map[string]any, string, error) {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return "", nil, "", err
	}
	defer tx.Rollback()
	ip, ipAllocationID, err := s.reservePrivateIP(r.Context(), tx, body.SubnetID, id, subnetCIDR)
	if err != nil {
		return "", nil, "", err
	}
	endpoint := map[string]any{}
	var endpointID, bind, url string
	var hostPort int
	if body.PublicEndpoint.Enabled {
		var portAllocID string
		hostPort, portAllocID, err = s.reservePublicPort(r.Context(), tx, id)
		if err != nil {
			return "", nil, "", err
		}
		bind = "127.0.0.1"
		if s.cfg.AllowLANPublicEndpoints {
			bind = "0.0.0.0"
		}
		url = fmt.Sprintf("http://localhost:%d", hostPort)
		endpointID = newID("ep")
		_ = portAllocID
		endpoint = map[string]any{"id": endpointID, "containerPort": body.PublicEndpoint.ContainerPort, "hostPort": hostPort, "bindAddress": bind, "url": url, "status": AllocationReserved}
	}
	spec := map[string]any{
		"name": body.Name, "imageId": img.ID, "imageRef": img.FullRef, "instanceType": it.ID,
		"vpcId": body.VpcID, "subnetId": body.SubnetID, "securityGroupIds": body.SecurityGroupIDs,
		"privateIp": ip, "publicEndpoint": body.PublicEndpoint, "env": body.Env,
		"command": body.Command, "tags": emptyMap(body.Tags), "ipAllocationId": ipAllocationID,
	}
	_, err = tx.ExecContext(r.Context(), `insert into instances (id,name,image_id,image_ref,instance_type,vcpu,memory_mb,account_id,project_id,environment_id,region,vpc_id,subnet_id,private_ip,status,runtime_status,readiness_status,desired_spec,warnings,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)`,
		id, body.Name, img.ID, img.FullRef, it.ID, it.VCPU, it.MemoryMB, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, body.VpcID, body.SubnetID, ip, StatusCreating, RuntimeUnknown, ReadinessStarting, mustJSON(spec), mustJSON(warnings), a.UserID, mustJSON(emptyMap(body.Tags)))
	if err != nil {
		return "", nil, "", err
	}
	for _, sg := range body.SecurityGroupIDs {
		if _, err := tx.ExecContext(r.Context(), `insert into instance_security_groups (instance_id,security_group_id) values ($1,$2)`, id, sg); err != nil {
			return "", nil, "", err
		}
	}
	if body.PublicEndpoint.Enabled {
		_, err = tx.ExecContext(r.Context(), `insert into instance_public_endpoints (id,instance_id,account_id,project_id,environment_id,region,container_port,host_port,bind_address,protocol,url,status,readiness_status) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
			endpointID, id, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, body.PublicEndpoint.ContainerPort, hostPort, bind, body.PublicEndpoint.Protocol, url, AllocationReserved, ReadinessUnknown)
		if err != nil {
			return "", nil, "", err
		}
	}
	_, _ = tx.ExecContext(r.Context(), `insert into usage_records (id,account_id,project_id,environment_id,region,resource_type,resource_id,delta,reason,request_id) values ($1,$2,$3,$4,$5,'instance',$6,1,'create',$7)`,
		newID("usage"), a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, id, requestID(r))
	if body.PublicEndpoint.Enabled {
		_, _ = tx.ExecContext(r.Context(), `insert into usage_records (id,account_id,project_id,environment_id,region,resource_type,resource_id,delta,reason,request_id) values ($1,$2,$3,$4,$5,'public_endpoint',$6,1,'create',$7)`,
			newID("usage"), a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, id, requestID(r))
	}
	jobID, err := s.enqueueJob(r.Context(), tx, a, "instance", id, "launch", requestID(r))
	if err != nil {
		return "", nil, "", err
	}
	if err := s.auditTx(r.Context(), tx, a, "compute:LaunchInstance", "compute", "instance", id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"reconcileJobId": jobID, "env": redactEnv(body.Env), "warnings": warnings}); err != nil {
		return "", nil, "", err
	}
	if err := s.instanceEventTx(r.Context(), tx, id, "desired_state", "Instance launch desired state recorded", map[string]any{"reconcileJobId": jobID}); err != nil {
		return "", nil, "", err
	}
	return ip, endpoint, jobID, tx.Commit()
}

func (s *Server) startInstance(w http.ResponseWriter, r *http.Request) {
	s.computeLifecycleAction(w, r, "compute:StartInstance", "start", StatusReconcilePending)
}
func (s *Server) stopInstance(w http.ResponseWriter, r *http.Request) {
	s.computeLifecycleAction(w, r, "compute:StopInstance", "stop", StatusReconcilePending)
}
func (s *Server) restartInstance(w http.ResponseWriter, r *http.Request) {
	s.computeLifecycleAction(w, r, "compute:RestartInstance", "restart", InstanceRestarting)
}
func (s *Server) syncInstance(w http.ResponseWriter, r *http.Request) {
	s.computeLifecycleAction(w, r, "compute:SyncInstance", "sync", StatusReconcilePending)
}

func (s *Server) terminateInstance(w http.ResponseWriter, r *http.Request) {
	s.computeLifecycleAction(w, r, "compute:TerminateInstance", "terminate", InstanceTerminating)
}

func (s *Server) computeLifecycleAction(w http.ResponseWriter, r *http.Request, action, op, status string) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	var current string
	if err := s.db.QueryRowContext(r.Context(), `select status from instances where id=$1 and project_id=$2 and deleted_at is null`, id, a.ProjectID).Scan(&current); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Instance not found", nil)
		return
	}
	if err := s.validateDockerAvailable(r.Context()); err != nil {
		_ = s.audit(r.Context(), a, action, "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusServiceUnavailable, "PROVIDER_UNAVAILABLE", "Docker provider is unavailable", map[string]any{"reason": err.Error()})
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to start instance action", nil)
		return
	}
	defer tx.Rollback()
	_, _ = tx.ExecContext(r.Context(), `update instances set status=$1, updated_at=now() where id=$2`, status, id)
	jobID, err := s.enqueueJob(r.Context(), tx, a, "instance", id, op, requestID(r))
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to enqueue compute reconcile job", nil)
		return
	}
	if err := s.auditTx(r.Context(), tx, a, action, "compute", "instance", id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"reconcileJobId": jobID, "previousStatus": current}); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to audit compute action", nil)
		return
	}
	_ = s.instanceEventTx(r.Context(), tx, id, op, "Instance action requested", map[string]any{"reconcileJobId": jobID})
	if err := tx.Commit(); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to commit compute action", nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	if failed, lastErr := s.reconcileJobFailed(r.Context(), jobID); failed {
		code, httpStatus := providerFailureCode(lastErr)
		_ = s.audit(r.Context(), a, action, "compute", "instance", id, "FAILED", lastErr, r.RemoteAddr, requestID(r), map[string]any{"reconcileJobId": jobID})
		s.fail(w, r, httpStatus, code, lastErr, map[string]any{"jobId": jobID})
		return
	}
	if op == "terminate" {
		deleted(w, r, id)
		return
	}
	inst, _ := s.instanceDetail(r.Context(), a, id)
	success(w, r, map[string]any{"instance": inst, "reconcileJobId": jobID})
}

func (s *Server) getInstance(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	inst, err := s.instanceDetail(r.Context(), a, id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Instance not found", nil)
		return
	}
	_ = s.audit(r.Context(), a, "compute:GetInstance", "compute", "instance", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	success(w, r, inst)
}

func (s *Server) instanceDetail(ctx context.Context, a *Actor, id string) (map[string]any, error) {
	row := s.db.QueryRowContext(ctx, `select id,name,image_id,image_ref,instance_type,vcpu::float8,memory_mb,vpc_id,subnet_id,private_ip,status,runtime_status,readiness_status,desired_spec,actual_state,warnings,created_at,updated_at from instances where id=$1 and project_id=$2 and deleted_at is null`, id, a.ProjectID)
	var name, imageID, imageRef, typ, vpcID, subnetID, ip, status, runtime, readiness string
	var vcpu float64
	var mem int
	var desired, actual, warnings json.RawMessage
	var created, updated time.Time
	if err := row.Scan(&id, &name, &imageID, &imageRef, &typ, &vcpu, &mem, &vpcID, &subnetID, &ip, &status, &runtime, &readiness, &desired, &actual, &warnings, &created, &updated); err != nil {
		return nil, err
	}
	sgs := s.instanceSecurityGroups(ctx, id)
	endpoints := s.instanceEndpoints(ctx, id)
	binding := s.instanceBinding(ctx, id)
	desiredOut := rawJSON(desired)
	if m, ok := desiredOut.(map[string]any); ok {
		if envMap, ok := m["env"].(map[string]any); ok {
			redacted := map[string]string{}
			for k, v := range envMap {
				redacted[k] = redactValue(k, fmt.Sprint(v))
			}
			m["env"] = redacted
		}
		desiredOut = m
	}
	return map[string]any{
		"id": id, "name": name, "imageId": imageID, "imageRef": imageRef, "instanceType": typ,
		"vcpu": vcpu, "memoryMb": mem, "vpcId": vpcID, "subnetId": subnetID, "localcloudPrivateIp": ip,
		"privateIp": ip, "status": status, "runtimeStatus": runtime, "readinessStatus": readiness,
		"desiredSpec": desiredOut, "actualState": rawJSON(actual), "warnings": rawJSON(warnings),
		"securityGroupIds": sgs, "publicEndpoints": endpoints, "providerBinding": binding,
		"createdAt": created, "updatedAt": updated,
	}, nil
}

func (s *Server) instanceSecurityGroups(ctx context.Context, id string) []string {
	rows, err := s.db.QueryContext(ctx, `select security_group_id from instance_security_groups where instance_id=$1 order by security_group_id`, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sg string
		_ = rows.Scan(&sg)
		out = append(out, sg)
	}
	return out
}

func (s *Server) instanceEndpoints(ctx context.Context, id string) []map[string]any {
	rows, err := s.db.QueryContext(ctx, `select id,container_port,host_port,bind_address,protocol,url,status,readiness_status,created_at from instance_public_endpoints where instance_id=$1 and deleted_at is null order by created_at`, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var eid, bind, proto, url, status, readiness string
		var cp, hp int
		var created time.Time
		_ = rows.Scan(&eid, &cp, &hp, &bind, &proto, &url, &status, &readiness, &created)
		out = append(out, map[string]any{"id": eid, "containerPort": cp, "hostPort": hp, "bindAddress": bind, "protocol": proto, "url": url, "status": status, "readinessStatus": readiness, "createdAt": created})
	}
	return out
}

func (s *Server) instanceBinding(ctx context.Context, id string) any {
	var provider, rid, name, status string
	var last sql.NullTime
	if err := s.db.QueryRowContext(ctx, `select provider,provider_resource_id,provider_resource_name,status,last_sync_at from compute_provider_bindings where instance_id=$1 order by created_at desc limit 1`, id).Scan(&provider, &rid, &name, &status, &last); err != nil {
		return nil
	}
	return map[string]any{"provider": provider, "providerResourceId": rid, "providerResourceName": name, "status": status, "lastSyncAt": timeOrNil(last)}
}

func (s *Server) reconcileComputeJob(ctx context.Context, jobID, instanceID, op string) {
	_, _ = s.db.ExecContext(ctx, `update reconcile_jobs set status=$1, attempts=attempts+1, updated_at=now() where id=$2`, JobRunning, jobID)
	var err error
	switch op {
	case "launch":
		err = s.reconcileLaunchInstance(ctx, instanceID)
	case "start":
		err = s.reconcileStartInstance(ctx, instanceID)
	case "stop":
		err = s.reconcileStopInstance(ctx, instanceID)
	case "restart":
		err = s.reconcileRestartInstance(ctx, instanceID)
	case "sync":
		err = s.reconcileSyncInstance(ctx, instanceID)
	case "terminate":
		err = s.reconcileTerminateInstance(ctx, instanceID)
	default:
		err = fmt.Errorf("unsupported compute operation %s", op)
	}
	if err != nil {
		_, _ = s.db.ExecContext(ctx, `update reconcile_jobs set status=$1,last_error=$2,updated_at=now() where id=$3`, JobFailed, safeProviderError(err), jobID)
		_ = s.instanceEvent(ctx, instanceID, "reconcile_failed", safeProviderError(err), map[string]any{"operation": op})
		return
	}
	_, _ = s.db.ExecContext(ctx, `update reconcile_jobs set status=$1, updated_at=now() where id=$2`, JobSucceeded, jobID)
}

func (s *Server) reconcileLaunchInstance(ctx context.Context, id string) error {
	inst, err := s.loadInstanceRuntimeSpec(ctx, id)
	if err != nil {
		return err
	}
	cli, err := s.requireDocker(ctx)
	if err != nil {
		_ = s.cleanupFailedLaunch(ctx, id, "")
		return err
	}
	defer cli.Close()
	containerName := "localcloud-" + id
	opCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	if existing, err := cli.ContainerInspect(opCtx, containerName); err == nil {
		if existing.Config == nil || existing.Config.Labels["localcloud.instance_id"] != id || existing.Config.Labels[localcloudContainerLabel] != "true" {
			_ = s.cleanupFailedLaunch(ctx, id, "")
			return errors.New("container name conflict with non-matching LocalCloud labels")
		}
		return s.syncContainerState(ctx, cli, id, existing.ID, containerName, true)
	}
	if err := s.ensureImage(ctx, cli, inst.ImageRef, id); err != nil {
		_ = s.cleanupFailedLaunch(ctx, id, "")
		return err
	}
	portSet := nat.PortSet{}
	portMap := nat.PortMap{}
	if inst.Endpoint.Enabled {
		p := nat.Port(fmt.Sprintf("%d/tcp", inst.Endpoint.ContainerPort))
		portSet[p] = struct{}{}
		portMap[p] = []nat.PortBinding{{HostIP: inst.Endpoint.BindAddress, HostPort: strconv.Itoa(inst.Endpoint.HostPort)}}
	}
	labels := map[string]string{
		localcloudContainerLabel:    "true",
		"localcloud.instance_id":    id,
		"localcloud.account_id":     inst.AccountID,
		"localcloud.project_id":     inst.ProjectID,
		"localcloud.environment_id": inst.EnvironmentID,
		"localcloud.region":         inst.Region,
		"localcloud.vpc_id":         inst.VpcID,
		"localcloud.subnet_id":      inst.SubnetID,
	}
	config := &container.Config{Image: inst.ImageRef, Env: envSlice(inst.Env), Labels: labels, ExposedPorts: portSet}
	hostConfig := &container.HostConfig{
		NetworkMode:  "bridge",
		PortBindings: portMap,
		Resources: container.Resources{
			Memory:   int64(inst.MemoryMB) * 1024 * 1024,
			NanoCPUs: int64(inst.VCPU * 1_000_000_000),
		},
		Privileged: false,
		CapAdd:     nil,
		Binds:      nil,
	}
	var platform *ocispec.Platform
	if s.cfg.DockerDefaultPlatform != "" {
		parts := strings.Split(s.cfg.DockerDefaultPlatform, "/")
		if len(parts) == 2 {
			platform = &ocispec.Platform{OS: parts[0], Architecture: parts[1]}
		}
	}
	createCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	created, err := cli.ContainerCreate(createCtx, config, hostConfig, &network.NetworkingConfig{}, platform, containerName)
	if err != nil {
		_ = s.cleanupFailedLaunch(ctx, id, "")
		return fmt.Errorf("PROVIDER_OPERATION_FAILED: %w", err)
	}
	if err := cli.ContainerStart(createCtx, created.ID, container.StartOptions{}); err != nil {
		_ = s.cleanupFailedLaunch(ctx, id, created.ID)
		return fmt.Errorf("PROVIDER_OPERATION_FAILED: %w", err)
	}
	return s.syncContainerState(ctx, cli, id, created.ID, containerName, true)
}

type instanceRuntimeSpec struct {
	ID            string
	ImageRef      string
	VCPU          float64
	MemoryMB      int
	AccountID     string
	ProjectID     string
	EnvironmentID string
	Region        string
	VpcID         string
	SubnetID      string
	Env           map[string]string
	Endpoint      endpointRuntimeSpec
}

type endpointRuntimeSpec struct {
	Enabled       bool
	ContainerPort int
	HostPort      int
	BindAddress   string
	URL           string
}

func (s *Server) loadInstanceRuntimeSpec(ctx context.Context, id string) (instanceRuntimeSpec, error) {
	var spec instanceRuntimeSpec
	var desired json.RawMessage
	err := s.db.QueryRowContext(ctx, `select id,image_ref,vcpu::float8,memory_mb,account_id,project_id,environment_id,region,vpc_id,subnet_id,desired_spec from instances where id=$1 and deleted_at is null`, id).
		Scan(&spec.ID, &spec.ImageRef, &spec.VCPU, &spec.MemoryMB, &spec.AccountID, &spec.ProjectID, &spec.EnvironmentID, &spec.Region, &spec.VpcID, &spec.SubnetID, &desired)
	if err != nil {
		return spec, err
	}
	var d struct {
		Env map[string]string `json:"env"`
	}
	_ = json.Unmarshal(desired, &d)
	spec.Env = d.Env
	var ep endpointRuntimeSpec
	var eid string
	if err := s.db.QueryRowContext(ctx, `select id,container_port,host_port,bind_address,url from instance_public_endpoints where instance_id=$1 and deleted_at is null and status in ('RESERVED','ACTIVE') limit 1`, id).Scan(&eid, &ep.ContainerPort, &ep.HostPort, &ep.BindAddress, &ep.URL); err == nil {
		ep.Enabled = true
	}
	spec.Endpoint = ep
	return spec, nil
}

func envSlice(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func (s *Server) ensureImage(ctx context.Context, cli *client.Client, ref, instanceID string) error {
	inspectCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	if _, _, err := cli.ImageInspectWithRaw(inspectCtx, ref); err == nil {
		return nil
	}
	pullCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerPullTimeoutSeconds)*time.Second)
	defer cancel()
	_ = s.instanceEvent(ctx, instanceID, "image_pull", "Pulling Docker image if not present locally", map[string]any{"image": ref})
	rc, err := cli.ImagePull(pullCtx, ref, image.PullOptions{})
	if err != nil {
		return fmt.Errorf("IMAGE_PULL_FAILED: %w", err)
	}
	defer rc.Close()
	if _, err := io.Copy(io.Discard, rc); err != nil {
		return fmt.Errorf("IMAGE_PULL_FAILED: %w", err)
	}
	_ = s.instanceEvent(ctx, instanceID, "image_pull", "Docker image available", map[string]any{"image": ref})
	return nil
}

func (s *Server) reconcileStartInstance(ctx context.Context, id string) error {
	cli, err := s.requireDocker(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()
	b, err := s.providerBinding(ctx, id)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider binding missing")
	}
	inspectCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	info, err := cli.ContainerInspect(inspectCtx, b.ProviderResourceID)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider resource missing")
	}
	if !safeLocalCloudContainer(info.Config.Labels, id) {
		return errors.New("container labels do not match LocalCloud instance")
	}
	if err := cli.ContainerStart(inspectCtx, b.ProviderResourceID, container.StartOptions{}); err != nil {
		return err
	}
	return s.syncContainerState(ctx, cli, id, b.ProviderResourceID, b.ProviderResourceName, true)
}

func (s *Server) reconcileStopInstance(ctx context.Context, id string) error {
	cli, err := s.requireDocker(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()
	b, err := s.providerBinding(ctx, id)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider binding missing")
	}
	opCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	info, err := cli.ContainerInspect(opCtx, b.ProviderResourceID)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider resource missing")
	}
	if !safeLocalCloudContainer(info.Config.Labels, id) {
		return errors.New("container labels do not match LocalCloud instance")
	}
	timeout := 10
	if err := cli.ContainerStop(opCtx, b.ProviderResourceID, container.StopOptions{Timeout: &timeout}); err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `update instances set status=$1,runtime_status=$2,readiness_status=$3,updated_at=now() where id=$4`, InstanceStopped, RuntimeStopped, ReadinessUnknown, id)
	_ = s.instanceEvent(ctx, id, "stopped", "Docker container stopped", map[string]any{"containerId": b.ProviderResourceID})
	return nil
}

func (s *Server) reconcileRestartInstance(ctx context.Context, id string) error {
	cli, err := s.requireDocker(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()
	b, err := s.providerBinding(ctx, id)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider binding missing")
	}
	opCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	info, err := cli.ContainerInspect(opCtx, b.ProviderResourceID)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider resource missing")
	}
	if !safeLocalCloudContainer(info.Config.Labels, id) {
		return errors.New("container labels do not match LocalCloud instance")
	}
	timeout := 10
	if err := cli.ContainerRestart(opCtx, b.ProviderResourceID, container.StopOptions{Timeout: &timeout}); err != nil {
		return err
	}
	return s.syncContainerState(ctx, cli, id, b.ProviderResourceID, b.ProviderResourceName, true)
}

func (s *Server) reconcileSyncInstance(ctx context.Context, id string) error {
	cli, err := s.requireDocker(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()
	b, err := s.providerBinding(ctx, id)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider binding missing")
	}
	return s.syncContainerState(ctx, cli, id, b.ProviderResourceID, b.ProviderResourceName, false)
}

func (s *Server) reconcileTerminateInstance(ctx context.Context, id string) error {
	cli, err := s.newDockerClient()
	if err == nil && s.cfg.DockerProviderEnabled {
		defer cli.Close()
		if b, berr := s.providerBinding(ctx, id); berr == nil {
			opCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
			defer cancel()
			if info, ierr := cli.ContainerInspect(opCtx, b.ProviderResourceID); ierr == nil && safeLocalCloudContainer(info.Config.Labels, id) {
				_ = cli.ContainerRemove(opCtx, b.ProviderResourceID, container.RemoveOptions{Force: true, RemoveVolumes: false})
			}
		}
	}
	_, _ = s.db.ExecContext(ctx, `update instances set status=$1,runtime_status=$2,readiness_status=$3,deleted_at=now(),updated_at=now() where id=$4`, InstanceTerminated, RuntimeStopped, ReadinessUnknown, id)
	_, _ = s.db.ExecContext(ctx, `update ip_allocations set status=$1,released_at=now() where resource_type='instance' and resource_id=$2 and released_at is null`, AllocationReleased, id)
	_, _ = s.db.ExecContext(ctx, `update public_port_allocations set status=$1,released_at=now() where resource_type='instance' and resource_id=$2 and released_at is null`, AllocationReleased, id)
	_, _ = s.db.ExecContext(ctx, `update instance_public_endpoints set status=$1,deleted_at=now() where instance_id=$2 and deleted_at is null`, AllocationReleased, id)
	_, _ = s.db.ExecContext(ctx, `update compute_provider_bindings set status=$1,updated_at=now(),last_sync_at=now() where instance_id=$2`, InstanceTerminated, id)
	_ = s.instanceEvent(ctx, id, "terminated", "Docker container removed and allocations released", nil)
	return nil
}

func (s *Server) syncContainerState(ctx context.Context, cli *client.Client, id, containerID, containerName string, checkReadiness bool) error {
	opCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
	defer cancel()
	info, err := cli.ContainerInspect(opCtx, containerID)
	if err != nil {
		return s.markProviderMissing(ctx, id, "provider resource missing")
	}
	if !safeLocalCloudContainer(info.Config.Labels, id) {
		return errors.New("container labels do not match LocalCloud instance")
	}
	runtime := RuntimeStopped
	status := InstanceStopped
	if info.State != nil && info.State.Running {
		runtime = RuntimeRunning
		status = InstanceRunning
	}
	readiness := ReadinessUnknown
	if checkReadiness && runtime == RuntimeRunning {
		readiness = s.checkEndpointReadiness(ctx, id)
	}
	actual := map[string]any{
		"provider": DockerProviderName, "providerResourceId": info.ID, "providerResourceName": containerName,
		"dockerState": info.State, "providerMissing": false,
		"resourceLimits": map[string]any{"enforced": true, "memoryLimitBytes": info.HostConfig.Memory, "nanoCPUs": info.HostConfig.NanoCPUs},
		"note":           "LocalCloud private IP is logical; Docker bridge IP may differ.",
	}
	_, _ = s.db.ExecContext(ctx, `insert into compute_provider_bindings (id,instance_id,provider,provider_resource_id,provider_resource_name,status,last_sync_at) values ($1,$2,$3,$4,$5,$6,now()) on conflict (provider,provider_resource_id) do update set instance_id=excluded.instance_id,provider_resource_name=excluded.provider_resource_name,status=excluded.status,last_sync_at=now(),updated_at=now()`,
		newID("binding"), id, DockerProviderName, info.ID, containerName, status)
	_, _ = s.db.ExecContext(ctx, `update instances set status=$1,runtime_status=$2,readiness_status=$3,actual_state=$4,updated_at=now() where id=$5`, status, runtime, readiness, mustJSON(actual), id)
	_, _ = s.db.ExecContext(ctx, `update ip_allocations set status=$1 where resource_type='instance' and resource_id=$2 and released_at is null`, AllocationActive, id)
	_, _ = s.db.ExecContext(ctx, `update public_port_allocations set status=$1 where resource_type='instance' and resource_id=$2 and released_at is null`, AllocationActive, id)
	_, _ = s.db.ExecContext(ctx, `update instance_public_endpoints set status=$1,readiness_status=$2 where instance_id=$3 and deleted_at is null`, AllocationActive, readiness, id)
	_ = s.instanceEvent(ctx, id, "synced", "Docker provider state synchronized", map[string]any{"runtimeStatus": runtime, "readinessStatus": readiness})
	return nil
}

func safeLocalCloudContainer(labels map[string]string, id string) bool {
	return labels != nil && labels[localcloudContainerLabel] == "true" && labels["localcloud.instance_id"] == id
}

func (s *Server) checkEndpointReadiness(ctx context.Context, id string) string {
	var url string
	if err := s.db.QueryRowContext(ctx, `select url from instance_public_endpoints where instance_id=$1 and deleted_at is null and protocol='http' limit 1`, id).Scan(&url); err != nil || url == "" {
		return ReadinessUnknown
	}
	checkCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerReadinessTimeoutSecs)*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(checkCtx, http.MethodGet, url, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ReadinessStarting
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 500 {
		return ReadinessReady
	}
	return ReadinessNotReady
}

func (s *Server) providerBinding(ctx context.Context, id string) (providerBinding, error) {
	var b providerBinding
	err := s.db.QueryRowContext(ctx, `select provider_resource_id,provider_resource_name from compute_provider_bindings where instance_id=$1 order by created_at desc limit 1`, id).Scan(&b.ProviderResourceID, &b.ProviderResourceName)
	return b, err
}

func (s *Server) markProviderMissing(ctx context.Context, id, msg string) error {
	actual := map[string]any{"provider": DockerProviderName, "providerMissing": true, "message": msg}
	_, _ = s.db.ExecContext(ctx, `update instances set status=$1,runtime_status=$2,actual_state=$3,updated_at=now() where id=$4`, StatusReconcileFailed, RuntimeMissing, mustJSON(actual), id)
	_ = s.instanceEvent(ctx, id, "provider_drift", "Provider resource missing", map[string]any{"message": msg})
	return errors.New("provider resource missing")
}

func (s *Server) cleanupFailedLaunch(ctx context.Context, id, containerID string) error {
	if containerID != "" {
		if cli, err := s.newDockerClient(); err == nil {
			defer cli.Close()
			opCtx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.DockerOperationTimeoutSecs)*time.Second)
			defer cancel()
			if info, ierr := cli.ContainerInspect(opCtx, containerID); ierr == nil && safeLocalCloudContainer(info.Config.Labels, id) {
				_ = cli.ContainerRemove(opCtx, containerID, container.RemoveOptions{Force: true})
			}
		}
	}
	_, _ = s.db.ExecContext(ctx, `update instances set status=$1,runtime_status=$2,readiness_status=$3,updated_at=now() where id=$4`, StatusFailed, RuntimeUnknown, ReadinessUnknown, id)
	_, _ = s.db.ExecContext(ctx, `update ip_allocations set status=$1,released_at=now() where resource_type='instance' and resource_id=$2 and status=$3`, AllocationReleased, id, AllocationReserved)
	_, _ = s.db.ExecContext(ctx, `update public_port_allocations set status=$1,released_at=now() where resource_type='instance' and resource_id=$2 and status=$3`, AllocationReleased, id, AllocationReserved)
	_, _ = s.db.ExecContext(ctx, `update instance_public_endpoints set status=$1,deleted_at=now() where instance_id=$2 and status=$3`, AllocationReleased, id, AllocationReserved)
	_ = s.instanceEvent(ctx, id, "cleanup", "Failed launch cleanup released reserved allocations", nil)
	return nil
}

func (s *Server) instanceLogs(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	tail := defaultInstanceLogsTail
	if v, err := strconv.Atoi(r.URL.Query().Get("tail")); err == nil && v > 0 {
		tail = v
	}
	if tail > maxInstanceLogsTail {
		tail = maxInstanceLogsTail
	}
	if !s.instanceInScope(r.Context(), a, id) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Instance not found", nil)
		return
	}
	cli, err := s.requireDocker(r.Context())
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceLogs", "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusServiceUnavailable, "PROVIDER_UNAVAILABLE", "Docker provider is unavailable", nil)
		return
	}
	defer cli.Close()
	b, err := s.providerBinding(r.Context(), id)
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceLogs", "compute", "instance", id, "FAILED", "Provider binding missing", r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusConflict, "RESOURCE_DRIFT_DETECTED", "Provider binding missing", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(s.cfg.DockerLogTimeoutSeconds)*time.Second)
	defer cancel()
	info, err := cli.ContainerInspect(ctx, b.ProviderResourceID)
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceLogs", "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusConflict, "RESOURCE_DRIFT_DETECTED", "Provider resource missing", map[string]any{"reason": safeProviderError(err)})
		return
	}
	if !safeLocalCloudContainer(info.Config.Labels, id) {
		_ = s.audit(r.Context(), a, "compute:GetInstanceLogs", "compute", "instance", id, "FAILED", "Container labels do not match LocalCloud instance", r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusBadGateway, "PROVIDER_OPERATION_FAILED", "Container labels do not match LocalCloud instance", nil)
		return
	}
	rc, err := cli.ContainerLogs(ctx, b.ProviderResourceID, container.LogsOptions{ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(tail)})
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceLogs", "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusBadGateway, "PROVIDER_OPERATION_FAILED", "Unable to read Docker logs", map[string]any{"reason": safeProviderError(err)})
		return
	}
	defer rc.Close()
	var stdout, stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(&stdout, &stderr, io.LimitReader(rc, maxLogBytes+1))
	combined := stdout.String() + stderr.String()
	truncated := len(combined) > maxLogBytes
	if truncated {
		combined = combined[:maxLogBytes]
	}
	_ = s.audit(r.Context(), a, "compute:GetInstanceLogs", "compute", "instance", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	success(w, r, map[string]any{"instanceId": id, "logs": combined, "tail": tail, "truncated": truncated})
}

func (s *Server) instanceStats(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if !s.instanceInScope(r.Context(), a, id) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Instance not found", nil)
		return
	}
	cli, err := s.requireDocker(r.Context())
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceStats", "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusServiceUnavailable, "PROVIDER_UNAVAILABLE", "Docker provider is unavailable", nil)
		return
	}
	defer cli.Close()
	b, err := s.providerBinding(r.Context(), id)
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceStats", "compute", "instance", id, "FAILED", "Provider binding missing", r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusConflict, "RESOURCE_DRIFT_DETECTED", "Provider binding missing", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(s.cfg.DockerStatsTimeoutSeconds)*time.Second)
	defer cancel()
	info, err := cli.ContainerInspect(ctx, b.ProviderResourceID)
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceStats", "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusConflict, "RESOURCE_DRIFT_DETECTED", "Provider resource missing", map[string]any{"reason": safeProviderError(err)})
		return
	}
	if !safeLocalCloudContainer(info.Config.Labels, id) {
		_ = s.audit(r.Context(), a, "compute:GetInstanceStats", "compute", "instance", id, "FAILED", "Container labels do not match LocalCloud instance", r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusBadGateway, "PROVIDER_OPERATION_FAILED", "Container labels do not match LocalCloud instance", nil)
		return
	}
	stats, err := cli.ContainerStatsOneShot(ctx, b.ProviderResourceID)
	if err != nil {
		_ = s.audit(r.Context(), a, "compute:GetInstanceStats", "compute", "instance", id, "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusGatewayTimeout, "PROVIDER_TIMEOUT", "Unable to read Docker stats snapshot", map[string]any{"reason": safeProviderError(err)})
		return
	}
	defer stats.Body.Close()
	var snapshot dockertypes.StatsJSON
	if err := json.NewDecoder(stats.Body).Decode(&snapshot); err != nil {
		s.fail(w, r, http.StatusBadGateway, "PROVIDER_OPERATION_FAILED", "Unable to decode Docker stats", nil)
		return
	}
	_ = s.audit(r.Context(), a, "compute:GetInstanceStats", "compute", "instance", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	success(w, r, map[string]any{
		"instanceId":      id,
		"cpuPercent":      dockerCPUPercent(snapshot),
		"memoryUsageMb":   float64(snapshot.MemoryStats.Usage) / 1024 / 1024,
		"memoryLimitMb":   float64(snapshot.MemoryStats.Limit) / 1024 / 1024,
		"networkRxBytes":  dockerNetworkBytes(snapshot, true),
		"networkTxBytes":  dockerNetworkBytes(snapshot, false),
		"blockReadBytes":  dockerBlockBytes(snapshot, true),
		"blockWriteBytes": dockerBlockBytes(snapshot, false),
	})
}

func (s *Server) listInstanceEvents(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if !s.instanceInScope(r.Context(), a, id) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Instance not found", nil)
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `select id,event_type,message,details,created_at from instance_events where instance_id=$1 order by created_at desc limit 200`, id)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list instance events", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var eid, typ, msg string
		var details json.RawMessage
		var created time.Time
		_ = rows.Scan(&eid, &typ, &msg, &details, &created)
		items = append(items, map[string]any{"id": eid, "eventType": typ, "message": msg, "details": rawJSON(details), "createdAt": created})
	}
	_ = s.audit(r.Context(), a, "compute:ListInstanceEvents", "compute", "instance", id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"count": len(items)})
	list(w, r, items, len(items))
}

func (s *Server) instanceInScope(ctx context.Context, a *Actor, id string) bool {
	return s.existsAny(ctx, `select 1 from instances where id=$1 and project_id=$2 and deleted_at is null`, id, a.ProjectID)
}

func dockerCPUPercent(s dockertypes.StatsJSON) float64 {
	cpuDelta := float64(s.CPUStats.CPUUsage.TotalUsage - s.PreCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(s.CPUStats.SystemUsage - s.PreCPUStats.SystemUsage)
	online := float64(s.CPUStats.OnlineCPUs)
	if online == 0 {
		online = float64(len(s.CPUStats.CPUUsage.PercpuUsage))
	}
	if systemDelta > 0 && cpuDelta > 0 && online > 0 {
		return (cpuDelta / systemDelta) * online * 100
	}
	return 0
}

func dockerNetworkBytes(s dockertypes.StatsJSON, rx bool) uint64 {
	var total uint64
	for _, n := range s.Networks {
		if rx {
			total += n.RxBytes
		} else {
			total += n.TxBytes
		}
	}
	return total
}

func dockerBlockBytes(s dockertypes.StatsJSON, read bool) uint64 {
	var total uint64
	for _, stat := range s.BlkioStats.IoServiceBytesRecursive {
		op := strings.ToLower(stat.Op)
		if read && op == "read" {
			total += stat.Value
		}
		if !read && op == "write" {
			total += stat.Value
		}
	}
	return total
}

func (s *Server) instanceEvent(ctx context.Context, instanceID, typ, message string, details any) error {
	if details == nil {
		details = map[string]any{}
	}
	_, err := s.db.ExecContext(ctx, `insert into instance_events (id,instance_id,event_type,message,details) values ($1,$2,$3,$4,$5)`, newID("event"), instanceID, typ, message, mustJSON(details))
	return err
}

func (s *Server) instanceEventTx(ctx context.Context, tx *sql.Tx, instanceID, typ, message string, details any) error {
	if details == nil {
		details = map[string]any{}
	}
	_, err := tx.ExecContext(ctx, `insert into instance_events (id,instance_id,event_type,message,details) values ($1,$2,$3,$4,$5)`, newID("event"), instanceID, typ, message, mustJSON(details))
	return err
}

func (s *Server) quotaLimit(ctx context.Context, a *Actor, rt string, fallback int) int {
	var limit int
	if err := s.db.QueryRowContext(ctx, `select quota_limit from quotas where project_id=$1 and environment_id=$2 and region=$3 and resource_type=$4`, a.ProjectID, a.EnvironmentID, a.Region, rt).Scan(&limit); err == nil {
		return limit
	}
	return fallback
}

func (s *Server) checkComputeLaunchQuota(ctx context.Context, a *Actor, it instanceType, wantsEndpoint bool) error {
	if s.countInstances(ctx, a)+1 > s.quotaLimit(ctx, a, "instance", 12) {
		return errors.New("instance quota exceeded")
	}
	if s.sumInstanceCPU(ctx, a)+it.VCPU > float64(s.quotaLimit(ctx, a, "compute_vcpu", s.cfg.ComputeCPUQuotaDefault))+0.0001 {
		return errors.New("compute CPU quota exceeded")
	}
	if s.sumInstanceMemory(ctx, a)+it.MemoryMB > s.quotaLimit(ctx, a, "compute_memory_mb", s.cfg.ComputeMemoryMBQuotaDefault) {
		return errors.New("compute memory quota exceeded")
	}
	if wantsEndpoint && s.countPublicEndpoints(ctx, a)+1 > s.quotaLimit(ctx, a, "public_endpoint", s.cfg.PublicEndpointQuotaDefault) {
		return errors.New("public endpoint quota exceeded")
	}
	return nil
}

func (s *Server) countInstances(ctx context.Context, a *Actor) int {
	var count int
	_ = s.db.QueryRowContext(ctx, `select count(*) from instances where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null and status not in ('TERMINATED','FAILED','RECONCILE_FAILED')`, a.ProjectID, a.EnvironmentID, a.Region).Scan(&count)
	return count
}

func (s *Server) sumInstanceCPU(ctx context.Context, a *Actor) float64 {
	var used sql.NullFloat64
	_ = s.db.QueryRowContext(ctx, `select sum(vcpu)::float8 from instances where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null and status not in ('TERMINATED','FAILED','RECONCILE_FAILED')`, a.ProjectID, a.EnvironmentID, a.Region).Scan(&used)
	if used.Valid {
		return used.Float64
	}
	return 0
}

func (s *Server) sumInstanceMemory(ctx context.Context, a *Actor) int {
	var used sql.NullInt64
	_ = s.db.QueryRowContext(ctx, `select sum(memory_mb) from instances where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null and status not in ('TERMINATED','FAILED','RECONCILE_FAILED')`, a.ProjectID, a.EnvironmentID, a.Region).Scan(&used)
	if used.Valid {
		return int(used.Int64)
	}
	return 0
}

func (s *Server) countPublicEndpoints(ctx context.Context, a *Actor) int {
	var count int
	_ = s.db.QueryRowContext(ctx, `select count(*) from instance_public_endpoints e join instances i on i.id=e.instance_id where i.project_id=$1 and i.environment_id=$2 and i.region=$3 and e.deleted_at is null and e.status in ('RESERVED','ACTIVE')`, a.ProjectID, a.EnvironmentID, a.Region).Scan(&count)
	return count
}

func (s *Server) instanceCostItems(ctx context.Context, a *Actor) ([]map[string]any, float64) {
	rows, err := s.db.QueryContext(ctx, `select instance_type,count(*),max(t.fake_monthly_cost)::float8 from instances i join instance_types t on t.id=i.instance_type where i.project_id=$1 and i.environment_id=$2 and i.region=$3 and i.deleted_at is null and i.status in ('RUNNING','STOPPED','CREATING','RESTARTING','RECONCILE_PENDING') group by instance_type order by instance_type`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		return nil, 0
	}
	defer rows.Close()
	var items []map[string]any
	var total float64
	for rows.Next() {
		var typ string
		var qty int
		var unit float64
		_ = rows.Scan(&typ, &qty, &unit)
		cost := unit * float64(qty)
		total += cost
		items = append(items, map[string]any{"resourceType": "instance:" + typ, "unitMonthlyCost": unit, "quantity": qty, "estimatedMonthlyCost": cost})
	}
	return items, total
}

func (s *Server) reservePrivateIP(ctx context.Context, tx *sql.Tx, subnetID, resourceID, cidr string) (string, string, error) {
	_, _ = tx.ExecContext(ctx, `select pg_advisory_xact_lock(hashtext($1))`, "ip:"+subnetID)
	rows, err := tx.QueryContext(ctx, `select private_ip from ip_allocations where subnet_id=$1 and released_at is null and status in ('RESERVED','ACTIVE')`, subnetID)
	if err != nil {
		return "", "", err
	}
	used := map[string]bool{}
	for rows.Next() {
		var ip string
		_ = rows.Scan(&ip)
		used[ip] = true
	}
	_ = rows.Close()
	ip, err := nextPrivateIPv4(cidr, used)
	if err != nil {
		return "", "", err
	}
	allocID := newID("ipalloc")
	_, err = tx.ExecContext(ctx, `insert into ip_allocations (id,subnet_id,resource_type,resource_id,private_ip,status) values ($1,$2,'instance',$3,$4,$5)`, allocID, subnetID, resourceID, ip, AllocationReserved)
	return ip, allocID, err
}

func nextPrivateIPv4(cidr string, used map[string]bool) (string, error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.Addr().Is4() {
		return "", errors.New("IP_POOL_EXHAUSTED")
	}
	start := ipv4ToUint32(p.Masked().Addr())
	bits := p.Bits()
	if bits > 30 {
		return "", errors.New("IP_POOL_EXHAUSTED")
	}
	size := uint32(1) << uint32(32-bits)
	first := start + 3 // network, simulated gateway, and simulated DNS/future IP are reserved.
	last := start + size - 2
	for n := first; n <= last; n++ {
		ip := uint32ToIPv4(n).String()
		if !used[ip] {
			return ip, nil
		}
	}
	return "", errors.New("IP_POOL_EXHAUSTED")
}

func ipv4ToUint32(addr netip.Addr) uint32 {
	b := addr.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func uint32ToIPv4(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

func (s *Server) reservePublicPort(ctx context.Context, tx *sql.Tx, resourceID string) (int, string, error) {
	_, _ = tx.ExecContext(ctx, `select pg_advisory_xact_lock(hashtext($1))`, "public_ports")
	bind := "127.0.0.1"
	if s.cfg.AllowLANPublicEndpoints {
		bind = "0.0.0.0"
	}
	rows, err := tx.QueryContext(ctx, `select host_port from public_port_allocations where bind_address=$1 and released_at is null and status in ('RESERVED','ACTIVE')`, bind)
	if err != nil {
		return 0, "", err
	}
	used := map[int]bool{}
	for rows.Next() {
		var port int
		_ = rows.Scan(&port)
		used[port] = true
	}
	_ = rows.Close()
	for port := s.cfg.PublicPortMin; port <= s.cfg.PublicPortMax; port++ {
		if !used[port] {
			id := newID("portalloc")
			_, err := tx.ExecContext(ctx, `insert into public_port_allocations (id,resource_type,resource_id,host_port,bind_address,status) values ($1,'instance',$2,$3,$4,$5)`, id, resourceID, port, bind, AllocationReserved)
			return port, id, err
		}
	}
	return 0, "", errors.New("PUBLIC_PORT_POOL_EXHAUSTED")
}

func redactEnv(env map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		out[k] = redactValue(k, v)
	}
	return out
}

func redactValue(key, value string) string {
	k := strings.ToUpper(key)
	for _, marker := range []string{"PASSWORD", "SECRET", "TOKEN", "KEY", "CREDENTIAL", "AUTH"} {
		if strings.Contains(k, marker) {
			return "********"
		}
	}
	return value
}

func (s *Server) computeActionByOperation(op string) string {
	switch op {
	case "launch":
		return "compute:LaunchInstance"
	case "start":
		return "compute:StartInstance"
	case "stop":
		return "compute:StopInstance"
	case "restart":
		return "compute:RestartInstance"
	case "sync":
		return "compute:SyncInstance"
	case "terminate":
		return "compute:TerminateInstance"
	default:
		return "compute:Unknown"
	}
}

func (s *Server) reconcileJobFailed(ctx context.Context, jobID string) (bool, string) {
	var status, lastErr string
	_ = s.db.QueryRowContext(ctx, `select status,last_error from reconcile_jobs where id=$1`, jobID).Scan(&status, &lastErr)
	return status == JobFailed, lastErr
}

func providerFailureCode(reason string) (string, int) {
	switch {
	case strings.Contains(reason, "IMAGE_PULL_FAILED"):
		return "IMAGE_PULL_FAILED", http.StatusBadGateway
	case strings.Contains(reason, "provider resource missing"):
		return "RESOURCE_DRIFT_DETECTED", http.StatusConflict
	case strings.Contains(strings.ToLower(reason), "timeout"):
		return "PROVIDER_TIMEOUT", http.StatusGatewayTimeout
	case strings.Contains(reason, "Docker provider disabled"), strings.Contains(reason, "Docker daemon unavailable"), strings.Contains(reason, "socket not mounted"):
		return "PROVIDER_UNAVAILABLE", http.StatusServiceUnavailable
	default:
		return "PROVIDER_OPERATION_FAILED", http.StatusBadGateway
	}
}
