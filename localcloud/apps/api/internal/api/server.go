package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	_ "github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"

	dbq "localcloud/apps/api/internal/db/sqlc"
	"localcloud/apps/api/internal/iam"
)

const (
	StatusCreating         = "CREATING"
	StatusActive           = "ACTIVE"
	StatusUpdating         = "UPDATING"
	StatusDeleting         = "DELETING"
	StatusDeleted          = "DELETED"
	StatusFailed           = "FAILED"
	StatusReconcilePending = "RECONCILE_PENDING"
	StatusReconcileFailed  = "RECONCILE_FAILED"

	JobPending   = "PENDING"
	JobRunning   = "RUNNING"
	JobSucceeded = "SUCCEEDED"
	JobFailed    = "FAILED"
)

type Config struct {
	DatabaseURL                 string
	APIPort                     string
	WebOrigin                   string
	SessionSecret               string
	DefaultRegion               string
	BcryptCost                  int
	DockerProviderEnabled       bool
	DockerHost                  string
	KubernetesProviderEnabled   bool
	PublicPortMin               int
	PublicPortMax               int
	AllowLANPublicEndpoints     bool
	ComputeCPUQuotaDefault      int
	ComputeMemoryMBQuotaDefault int
	ComputeMaxSingleMemoryMB    int
	ComputeMaxSingleCPU         int
	PublicEndpointQuotaDefault  int
	DockerPullTimeoutSeconds    int
	DockerOperationTimeoutSecs  int
	DockerLogTimeoutSeconds     int
	DockerStatsTimeoutSeconds   int
	DockerReadinessTimeoutSecs  int
	DockerDefaultPlatform       string
	AllowCommandOverride        bool
	ReconcileMode               string
}

func LoadConfig() Config {
	cost, _ := strconv.Atoi(env("BCRYPT_COST", "12"))
	return Config{
		DatabaseURL:                 env("DATABASE_URL", "postgres://localcloud:localcloud@localhost:5432/localcloud?sslmode=disable"),
		APIPort:                     env("API_PORT", "8080"),
		WebOrigin:                   env("WEB_ORIGIN", "http://localhost:5173"),
		SessionSecret:               env("SESSION_SECRET", "local-dev-change-me"),
		DefaultRegion:               env("DEFAULT_REGION", "local-1"),
		BcryptCost:                  cost,
		DockerProviderEnabled:       envBool("DOCKER_PROVIDER_ENABLED", true),
		DockerHost:                  env("DOCKER_HOST", "unix:///var/run/docker.sock"),
		KubernetesProviderEnabled:   envBool("KUBERNETES_PROVIDER_ENABLED", false),
		PublicPortMin:               envInt("LOCALCLOUD_PUBLIC_PORT_MIN", 10080),
		PublicPortMax:               envInt("LOCALCLOUD_PUBLIC_PORT_MAX", 10999),
		AllowLANPublicEndpoints:     envBool("LOCALCLOUD_ALLOW_LAN_PUBLIC_ENDPOINTS", false),
		ComputeCPUQuotaDefault:      envInt("LOCALCLOUD_COMPUTE_CPU_QUOTA_DEFAULT", 8),
		ComputeMemoryMBQuotaDefault: envInt("LOCALCLOUD_COMPUTE_MEMORY_MB_QUOTA_DEFAULT", 16384),
		ComputeMaxSingleMemoryMB:    envInt("LOCALCLOUD_COMPUTE_MAX_SINGLE_INSTANCE_MEMORY_MB", 12288),
		ComputeMaxSingleCPU:         envInt("LOCALCLOUD_COMPUTE_MAX_SINGLE_INSTANCE_CPU", 6),
		PublicEndpointQuotaDefault:  envInt("LOCALCLOUD_PUBLIC_ENDPOINT_QUOTA_DEFAULT", 8),
		DockerPullTimeoutSeconds:    envInt("LOCALCLOUD_DOCKER_PULL_TIMEOUT_SECONDS", 300),
		DockerOperationTimeoutSecs:  envInt("LOCALCLOUD_DOCKER_OPERATION_TIMEOUT_SECONDS", 60),
		DockerLogTimeoutSeconds:     envInt("LOCALCLOUD_DOCKER_LOG_TIMEOUT_SECONDS", 10),
		DockerStatsTimeoutSeconds:   envInt("LOCALCLOUD_DOCKER_STATS_TIMEOUT_SECONDS", 10),
		DockerReadinessTimeoutSecs:  envInt("LOCALCLOUD_DOCKER_READINESS_TIMEOUT_SECONDS", 5),
		DockerDefaultPlatform:       env("LOCALCLOUD_DOCKER_DEFAULT_PLATFORM", ""),
		AllowCommandOverride:        envBool("LOCALCLOUD_ALLOW_COMMAND_OVERRIDE", false),
		ReconcileMode:               env("RECONCILE_MODE", "inline"),
	}
}

func env(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

func envInt(k string, fallback int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return fallback
}

func envBool(k string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
	if v == "" {
		return fallback
	}
	return v == "true" || v == "1" || v == "yes"
}

type Server struct {
	db      *sql.DB
	queries *dbq.Queries
	cfg     Config
	log     *slog.Logger
	limMu   sync.Mutex
	limiter map[string][]time.Time
}

func NewServer(db *sql.DB, cfg Config, log *slog.Logger) *Server {
	return &Server{db: db, queries: dbq.New(db), cfg: cfg, log: log, limiter: map[string][]time.Time{}}
}

func OpenDB(databaseURL string) (*sql.DB, error) {
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(15 * time.Minute)
	return db, db.Ping()
}

type ctxKey string

const (
	requestIDKey ctxKey = "requestID"
	actorKey     ctxKey = "actor"
	actionKey    ctxKey = "action"
)

type Actor struct {
	UserID        string `json:"id"`
	Username      string `json:"username"`
	AccountID     string `json:"accountId"`
	AccountName   string `json:"accountName"`
	ProjectID     string `json:"projectId"`
	ProjectName   string `json:"projectName"`
	EnvironmentID string `json:"environmentId"`
	Environment   string `json:"environment"`
	Region        string `json:"region"`
	AuthType      string `json:"authType"`
}

type apiError struct {
	Error struct {
		Code      string         `json:"code"`
		Message   string         `json:"message"`
		RequestID string         `json:"requestId"`
		Details   map[string]any `json:"details"`
	} `json:"error"`
}

func requestID(r *http.Request) string {
	if v, ok := r.Context().Value(requestIDKey).(string); ok {
		return v
	}
	return "req_unknown"
}

func actorFrom(r *http.Request) *Actor {
	if v, ok := r.Context().Value(actorKey).(*Actor); ok {
		return v
	}
	return nil
}

func actionFrom(r *http.Request) string {
	if v, ok := r.Context().Value(actionKey).(string); ok {
		return v
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func success(w http.ResponseWriter, r *http.Request, data any) {
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "requestId": requestID(r)})
}

func created(w http.ResponseWriter, r *http.Request, data any) {
	writeJSON(w, http.StatusCreated, map[string]any{"data": data, "requestId": requestID(r)})
}

func deleted(w http.ResponseWriter, r *http.Request, id string) {
	success(w, r, map[string]any{"deleted": true, "id": id})
}

func list(w http.ResponseWriter, r *http.Request, items any, total int) {
	limit, offset := limitOffset(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      items,
		"pagination": map[string]any{"limit": limit, "offset": offset, "total": total},
		"requestId":  requestID(r),
	})
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, status int, code, msg string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	if shouldAuditFailure(status, code) {
		if actor := actorFrom(r); actor != nil {
			if action := actionFrom(r); action != "" {
				_ = s.audit(r.Context(), actor, action, serviceFromAction(action), "", "", "FAILED", code, r.RemoteAddr, requestID(r), map[string]any{"message": msg})
			}
		}
	}
	var out apiError
	out.Error.Code = code
	out.Error.Message = msg
	out.Error.RequestID = requestID(r)
	out.Error.Details = details
	writeJSON(w, status, out)
}

func shouldAuditFailure(status int, code string) bool {
	if status < 400 {
		return false
	}
	switch code {
	case "UNAUTHENTICATED", "ACCESS_DENIED":
		return false
	default:
		return true
	}
}

func limitOffset(r *http.Request) (int, int) {
	limit := 50
	offset := 0
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 200 {
		limit = v
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && v >= 0 {
		offset = v
	}
	return limit, offset
}

func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.requestMiddleware)
	r.Use(s.corsMiddleware)
	r.Use(s.recoverMiddleware)

	r.Get("/healthz", s.healthz)
	r.Get("/readyz", s.readyz)

	r.Route("/v1", func(r chi.Router) {
		r.Post("/auth/login", s.login)
		r.With(s.requireAuthOnly, s.idempotencyMiddleware).Post("/auth/logout", s.logout)
		r.With(s.requireAuthOnly).Get("/me", s.me)

		r.With(s.requireAction("provider:ListCapabilities")).Get("/provider-capabilities", s.providerCapabilities)
		r.With(s.requireAction("reconcile:GetJob")).Get("/reconcile-jobs/{id}", s.getReconcileJob)
		r.With(s.requireAction("resource:ListResources")).Get("/resources", s.resourceExplorer)
		r.With(s.requireAction("audit:ListEvents")).Get("/audit-events", s.auditEvents)
		r.With(s.requireAction("quota:GetQuota")).Get("/quotas", s.quotas)
		r.With(s.requireAction("quota:UpdateQuota"), s.idempotencyMiddleware).Post("/quotas", s.updateQuota)
		r.With(s.requireAction("quota:GetUsage")).Get("/usage", s.usage)
		r.With(s.requireAction("billing:GetCost")).Get("/costs", s.costs)

		r.With(s.requireAction("compute:ListImages")).Get("/compute/images", s.listComputeImages)
		r.With(s.requireAction("compute:ListInstanceTypes")).Get("/compute/instance-types", s.listInstanceTypes)
		r.With(s.requireAction("compute:ListWorkloadProfiles")).Get("/compute/workload-profiles", s.listWorkloadProfiles)
		r.With(s.requireAction("compute:ListInstances")).Get("/instances", s.listInstances)
		r.With(s.requireAction("compute:LaunchInstance"), s.idempotencyMiddleware).Post("/instances", s.launchInstance)
		r.With(s.requireAction("compute:GetInstance")).Get("/instances/{id}", s.getInstance)
		r.With(s.requireAction("compute:StartInstance"), s.idempotencyMiddleware).Post("/instances/{id}/start", s.startInstance)
		r.With(s.requireAction("compute:StopInstance"), s.idempotencyMiddleware).Post("/instances/{id}/stop", s.stopInstance)
		r.With(s.requireAction("compute:RestartInstance"), s.idempotencyMiddleware).Post("/instances/{id}/restart", s.restartInstance)
		r.With(s.requireAction("compute:SyncInstance"), s.idempotencyMiddleware).Post("/instances/{id}/sync", s.syncInstance)
		r.With(s.requireAction("compute:TerminateInstance"), s.idempotencyMiddleware).Delete("/instances/{id}", s.terminateInstance)
		r.With(s.requireAction("compute:GetInstanceLogs")).Get("/instances/{id}/logs", s.instanceLogs)
		r.With(s.requireAction("compute:GetInstanceStats")).Get("/instances/{id}/stats", s.instanceStats)
		r.With(s.requireAction("compute:ListInstanceEvents")).Get("/instances/{id}/events", s.listInstanceEvents)

		r.Route("/iam", func(r chi.Router) {
			r.With(s.requireAction("iam:ListUsers")).Get("/users", s.listUsers)
			r.With(s.requireAction("iam:CreateUser"), s.idempotencyMiddleware).Post("/users", s.createUser)
			r.With(s.requireAction("iam:GetUser")).Get("/users/{id}", s.getUser)
			r.With(s.requireAction("iam:ListAccessKeys")).Get("/users/{id}/access-keys", s.listAccessKeys)
			r.With(s.requireAction("iam:ListGroups")).Get("/groups", s.listGroups)
			r.With(s.requireAction("iam:CreateGroup"), s.idempotencyMiddleware).Post("/groups", s.createGroup)
			r.With(s.requireAction("iam:ListGroupUsers")).Get("/groups/{id}/users", s.listGroupUsers)
			r.With(s.requireAction("iam:AddUserToGroup"), s.idempotencyMiddleware).Post("/groups/{id}/users", s.addUserToGroup)
			r.With(s.requireAction("iam:RemoveUserFromGroup"), s.idempotencyMiddleware).Delete("/groups/{id}/users/{user_id}", s.removeUserFromGroup)
			r.With(s.requireAction("iam:ListPolicies")).Get("/policies", s.listPolicies)
			r.With(s.requireAction("iam:CreatePolicy"), s.idempotencyMiddleware).Post("/policies", s.createPolicy)
			r.With(s.requireAction("iam:AttachPolicy"), s.idempotencyMiddleware).Post("/attach-policy", s.attachPolicy)
			r.With(s.requireAction("iam:CreateAccessKey"), s.idempotencyMiddleware).Post("/access-keys", s.createAccessKey)
			r.With(s.requireAction("iam:DisableAccessKey"), s.idempotencyMiddleware).Post("/access-keys/{id}/disable", s.disableAccessKey)
			r.With(s.requireAction("iam:DeleteAccessKey"), s.idempotencyMiddleware).Delete("/access-keys/{id}", s.deleteAccessKey)
			r.With(s.requireAction("iam:SimulatePolicy")).Post("/simulate", s.simulatePolicy)
		})

		r.With(s.requireAction("vpc:ListVpcs")).Get("/vpcs", s.listVpcs)
		r.With(s.requireAction("vpc:CreateVpc"), s.idempotencyMiddleware).Post("/vpcs", s.createVpc)
		r.With(s.requireAction("vpc:GetVpc")).Get("/vpcs/{id}", s.getVpc)
		r.With(s.requireAction("vpc:DeleteVpc"), s.idempotencyMiddleware).Delete("/vpcs/{id}", s.deleteVpc)

		r.With(s.requireAction("vpc:ListSubnets")).Get("/subnets", s.listSubnets)
		r.With(s.requireAction("vpc:CreateSubnet"), s.idempotencyMiddleware).Post("/subnets", s.createSubnet)
		r.With(s.requireAction("vpc:GetSubnet")).Get("/subnets/{id}", s.getSubnet)
		r.With(s.requireAction("vpc:DeleteSubnet"), s.idempotencyMiddleware).Delete("/subnets/{id}", s.deleteSubnet)

		r.With(s.requireAction("vpc:ListRouteTables")).Get("/route-tables", s.listRouteTables)
		r.With(s.requireAction("vpc:CreateRouteTable"), s.idempotencyMiddleware).Post("/route-tables", s.createRouteTable)
		r.With(s.requireAction("vpc:DeleteRouteTable"), s.idempotencyMiddleware).Delete("/route-tables/{id}", s.deleteRouteTable)
		r.With(s.requireAction("vpc:ListRoutes")).Get("/route-tables/{id}/routes", s.listRoutes)
		r.With(s.requireAction("vpc:CreateRoute"), s.idempotencyMiddleware).Post("/route-tables/{id}/routes", s.createRoute)
		r.With(s.requireAction("vpc:DeleteRoute"), s.idempotencyMiddleware).Delete("/route-tables/{id}/routes/{route_id}", s.deleteRoute)
		r.With(s.requireAction("vpc:AssociateRouteTable"), s.idempotencyMiddleware).Post("/route-table-associations", s.associateRouteTable)
		r.With(s.requireAction("vpc:DisassociateRouteTable"), s.idempotencyMiddleware).Delete("/route-table-associations/{id}", s.disassociateRouteTable)

		r.With(s.requireAction("vpc:ListInternetGateways")).Get("/internet-gateways", s.listInternetGateways)
		r.With(s.requireAction("vpc:CreateInternetGateway"), s.idempotencyMiddleware).Post("/internet-gateways", s.createInternetGateway)
		r.With(s.requireAction("vpc:AttachInternetGateway"), s.idempotencyMiddleware).Post("/internet-gateways/{id}/attach", s.attachInternetGateway)
		r.With(s.requireAction("vpc:DetachInternetGateway"), s.idempotencyMiddleware).Post("/internet-gateways/{id}/detach", s.detachInternetGateway)
		r.With(s.requireAction("vpc:DeleteInternetGateway"), s.idempotencyMiddleware).Delete("/internet-gateways/{id}", s.deleteInternetGateway)

		r.With(s.requireAction("vpc:ListSecurityGroups")).Get("/security-groups", s.listSecurityGroups)
		r.With(s.requireAction("vpc:CreateSecurityGroup"), s.idempotencyMiddleware).Post("/security-groups", s.createSecurityGroup)
		r.With(s.requireAction("vpc:GetSecurityGroup")).Get("/security-groups/{id}", s.getSecurityGroup)
		r.With(s.requireAction("vpc:DeleteSecurityGroup"), s.idempotencyMiddleware).Delete("/security-groups/{id}", s.deleteSecurityGroup)
		r.With(s.requireAction("vpc:AuthorizeSecurityGroupRule"), s.idempotencyMiddleware).Post("/security-groups/{id}/rules", s.createSecurityGroupRule)
		r.With(s.requireAction("vpc:RevokeSecurityGroupRule"), s.idempotencyMiddleware).Delete("/security-groups/{id}/rules/{rule_id}", s.deleteSecurityGroupRule)
		r.With(s.requireAction("vpc:GetNetworkTopology")).Get("/network/topology", s.networkTopology)

		r.With(s.requireAction("iac:ListStacks")).Get("/stacks", s.listStacks)
		r.With(s.requireAction("iac:ValidateStack")).Post("/stacks/validate", s.validateStack)
		r.With(s.requireAction("iac:PlanStack")).Post("/stacks/plan", s.planStack)
		r.With(s.requireAction("iac:ApplyStack"), s.idempotencyMiddleware).Post("/stacks/apply", s.applyStack)
		r.With(s.requireAction("iac:GetStack")).Get("/stacks/{id}", s.getStack)
		r.With(s.requireAction("iac:ListStackResources")).Get("/stacks/{id}/resources", s.listStackResources)
		r.With(s.requireAction("iac:ListStackEvents")).Get("/stacks/{id}/events", s.listStackEvents)
		r.With(s.requireAction("iac:DestroyStack"), s.idempotencyMiddleware).Post("/stacks/{id}/destroy", s.destroyStack)

		r.Route("/future", func(r chi.Router) {
			r.With(s.requireAuthOnly).MethodFunc(http.MethodGet, "/*", s.notImplemented)
			r.With(s.requireAuthOnly).MethodFunc(http.MethodPost, "/*", s.notImplemented)
			r.With(s.requireAuthOnly).MethodFunc(http.MethodDelete, "/*", s.notImplemented)
		})
	})
	return r
}

func (s *Server) requestMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := r.Header.Get("X-Request-Id")
		if rid == "" {
			rid = newID("req")
		}
		w.Header().Set("X-Request-Id", rid)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, rid)))
	})
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "request_id", requestID(r), "panic", rec)
				s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Internal server error", nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == s.cfg.WebOrigin || origin == "http://localhost:5173" || origin == "http://127.0.0.1:5173" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Request-Id, Idempotency-Key, X-LC-Access-Key-Id, X-LC-Secret-Access-Key")
			w.Header().Set("Access-Control-Allow-Methods", "GET,POST,DELETE,OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type captureResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newCaptureResponseWriter() *captureResponseWriter {
	return &captureResponseWriter{header: make(http.Header)}
}

func (w *captureResponseWriter) Header() http.Header {
	return w.header
}

func (w *captureResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *captureResponseWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(b)
}

func (s *Server) idempotencyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost && r.Method != http.MethodDelete {
			next.ServeHTTP(w, r)
			return
		}
		if len(key) > 256 {
			s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Idempotency-Key is too long", nil)
			return
		}
		actor := actorFrom(r)
		if actor == nil {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Unable to read request body", nil)
			return
		}
		_ = r.Body.Close()
		route := idempotencyRoute(r)
		keyHash := hashToken(key)
		requestHash := hashToken(string(body))
		lockKey := advisoryLockKey(actor.UserID, route, keyHash)
		conn, err := s.db.Conn(r.Context())
		if err != nil {
			s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to check idempotency key", nil)
			return
		}
		defer conn.Close()
		if _, err := conn.ExecContext(r.Context(), `select pg_advisory_lock($1)`, lockKey); err != nil {
			s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to lock idempotency key", nil)
			return
		}
		defer conn.ExecContext(context.Background(), `select pg_advisory_unlock($1)`, lockKey)

		var storedHash string
		var storedResponse json.RawMessage
		var storedStatus int
		err = conn.QueryRowContext(r.Context(), `select request_hash,response,status_code from idempotency_keys where actor_id=$1 and route=$2 and key_hash=$3`, actor.UserID, route, keyHash).Scan(&storedHash, &storedResponse, &storedStatus)
		if err == nil {
			if storedHash != requestHash {
				s.fail(w, r, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Idempotency-Key was already used with a different request body", nil)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Idempotent-Replay", "true")
			w.WriteHeader(storedStatus)
			_, _ = w.Write(storedResponse)
			return
		}
		if err != sql.ErrNoRows {
			s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to check idempotency key", nil)
			return
		}

		captured := newCaptureResponseWriter()
		replayableRequest := r.Clone(r.Context())
		replayableRequest.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(captured, replayableRequest)
		status := captured.status
		if status == 0 {
			status = http.StatusOK
		}
		if status >= 200 && status < 300 && captured.body.Len() > 0 {
			if _, err := conn.ExecContext(r.Context(), `insert into idempotency_keys (id,actor_id,route,key_hash,request_hash,response,status_code) values ($1,$2,$3,$4,$5,$6,$7)`,
				newID("idem"), actor.UserID, route, keyHash, requestHash, string(captured.body.Bytes()), status); err != nil {
				s.log.Error("failed to store idempotency result", "request_id", requestID(r), "route", route, "error", err)
			}
		}
		copyHeader(w.Header(), captured.header)
		w.WriteHeader(status)
		_, _ = w.Write(captured.body.Bytes())
	})
}

func idempotencyRoute(r *http.Request) string {
	return r.Method + " " + r.URL.Path
}

func advisoryLockKey(parts ...string) int64 {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

func copyHeader(dst, src http.Header) {
	for k, values := range src {
		for _, v := range values {
			dst.Add(k, v)
		}
	}
}

func (s *Server) requireAuthOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, err := s.authenticate(r)
		if err != nil {
			s.fail(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication required", nil)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorKey, actor)))
	})
}

func (s *Server) requireAction(action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actor, err := s.authenticate(r)
			if err != nil {
				s.fail(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Authentication required", nil)
				return
			}
			result, err := s.evaluate(r.Context(), actor.UserID, action, "*")
			if err != nil {
				s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to evaluate IAM policy", nil)
				return
			}
			if result.Decision != iam.Allow {
				_ = s.audit(r.Context(), actor, action, serviceFromAction(action), "", "", "DENIED", string(result.Decision), r.RemoteAddr, requestID(r), nil)
				s.fail(w, r, http.StatusForbidden, "ACCESS_DENIED", "User is not authorized to perform this action", map[string]any{"decision": result.Decision, "action": action})
				return
			}
			ctx := context.WithValue(r.Context(), actorKey, actor)
			ctx = context.WithValue(ctx, actionKey, action)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func serviceFromAction(action string) string {
	if i := strings.Index(action, ":"); i > 0 {
		return action[:i]
	}
	return "system"
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	success(w, r, map[string]any{"status": "ok"})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.db.PingContext(ctx); err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "INTERNAL_ERROR", "Database is not ready", nil)
		return
	}
	required := []string{"goose_db_version", "organizations", "accounts", "projects", "environments", "users", "policies"}
	tables, err := s.queries.ReadyBaseTables(ctx, required)
	if err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "INTERNAL_ERROR", "Readiness check failed", nil)
		return
	}
	found := map[string]bool{}
	for _, table := range tables {
		found[table] = true
	}
	for _, table := range required {
		if !found[table] {
			s.fail(w, r, http.StatusServiceUnavailable, "INTERNAL_ERROR", "Readiness check failed", map[string]any{"table": table})
			return
		}
	}
	if _, err := s.queries.CountOrganizations(ctx); err != nil {
		s.fail(w, r, http.StatusServiceUnavailable, "INTERNAL_ERROR", "Base table query failed", nil)
		return
	}
	success(w, r, map[string]any{"status": "ready"})
}

func (s *Server) notImplemented(w http.ResponseWriter, r *http.Request) {
	s.fail(w, r, http.StatusNotImplemented, "NOT_IMPLEMENTED", "This service is planned and not implemented in V1", nil)
}

func decode[T any](w http.ResponseWriter, r *http.Request, s *Server) (T, bool) {
	var v T
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid JSON request body", nil)
		return v, false
	}
	return v, true
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func randomToken() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func randomSecret() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return "lc_secret_" + hex.EncodeToString(b[:])
}

func hashToken(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func nullString(v string) sql.NullString {
	if v == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: v, Valid: true}
}

func (s *Server) authenticate(r *http.Request) (*Actor, error) {
	if keyID := r.Header.Get("X-LC-Access-Key-Id"); keyID != "" {
		return s.authenticateAccessKey(r.Context(), keyID, r.Header.Get("X-LC-Secret-Access-Key"))
	}
	cookie, err := r.Cookie("lc_session")
	if err != nil || cookie.Value == "" {
		return nil, errors.New("missing session")
	}
	return s.authenticateSession(r.Context(), cookie.Value)
}

func (s *Server) authenticateSession(ctx context.Context, token string) (*Actor, error) {
	row := s.db.QueryRowContext(ctx, `
select u.id, u.username, a.id, a.name, p.id, p.name, e.id, e.name, e.region
from sessions ss
join users u on u.id=ss.user_id
join accounts a on a.id=ss.account_id
join projects p on p.id=ss.project_id
join environments e on e.id=ss.environment_id
where ss.token_hash=$1 and ss.revoked_at is null and ss.expires_at > now() and u.status='ACTIVE'`, hashToken(token))
	var a Actor
	if err := row.Scan(&a.UserID, &a.Username, &a.AccountID, &a.AccountName, &a.ProjectID, &a.ProjectName, &a.EnvironmentID, &a.Environment, &a.Region); err != nil {
		return nil, err
	}
	a.AuthType = "session"
	return &a, nil
}

func (s *Server) authenticateAccessKey(ctx context.Context, keyID, secret string) (*Actor, error) {
	if secret == "" {
		return nil, errors.New("missing access key secret")
	}
	row := s.db.QueryRowContext(ctx, `
select ak.secret_hash, u.id, u.username, a.id, a.name, p.id, p.name, e.id, e.name, e.region
from access_keys ak
join users u on u.id=ak.user_id
join accounts a on a.id=ak.account_id
join projects p on p.account_id=a.id
join environments e on e.project_id=p.id
where ak.id=$1 and ak.status='ACTIVE' and ak.deleted_at is null and u.status='ACTIVE'
order by p.created_at, e.created_at limit 1`, keyID)
	var secretHash string
	var a Actor
	if err := row.Scan(&secretHash, &a.UserID, &a.Username, &a.AccountID, &a.AccountName, &a.ProjectID, &a.ProjectName, &a.EnvironmentID, &a.Environment, &a.Region); err != nil {
		return nil, err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(secretHash), []byte(secret)); err != nil {
		return nil, err
	}
	_, _ = s.db.ExecContext(ctx, `update access_keys set last_used_at=now() where id=$1`, keyID)
	a.AuthType = "access_key"
	return &a, nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	type req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" || body.Password == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "username and password are required", nil)
		return
	}
	if !s.allowLogin(r.RemoteAddr, body.Username) {
		s.fail(w, r, http.StatusTooManyRequests, "UNAUTHENTICATED", "Too many login attempts", nil)
		return
	}
	row := s.db.QueryRowContext(r.Context(), `
select u.id, u.username, u.password_hash, a.id, a.name, p.id, p.name, e.id, e.name, e.region
from users u
join accounts a on a.id=u.account_id
join projects p on p.account_id=a.id
join environments e on e.project_id=p.id
where u.username=$1 and u.status='ACTIVE'
order by p.created_at, e.created_at limit 1`, body.Username)
	var hash sql.NullString
	var a Actor
	if err := row.Scan(&a.UserID, &a.Username, &hash, &a.AccountID, &a.AccountName, &a.ProjectID, &a.ProjectName, &a.EnvironmentID, &a.Environment, &a.Region); err != nil || !hash.Valid {
		s.fail(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid username or password", nil)
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash.String), []byte(body.Password)); err != nil {
		s.fail(w, r, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid username or password", nil)
		return
	}
	token := randomToken()
	sessionID := newID("sess")
	_, err := s.db.ExecContext(r.Context(), `insert into sessions (id,user_id,account_id,project_id,environment_id,token_hash,expires_at) values ($1,$2,$3,$4,$5,$6,now()+interval '12 hours')`,
		sessionID, a.UserID, a.AccountID, a.ProjectID, a.EnvironmentID, hashToken(token))
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to create session", nil)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "lc_session", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: false, MaxAge: 12 * 3600})
	a.AuthType = "session"
	_ = s.audit(r.Context(), &a, "auth:Login", "auth", "session", sessionID, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	success(w, r, map[string]any{"user": userMap(a), "account": ctxObj(a.AccountID, a.AccountName), "project": ctxObj(a.ProjectID, a.ProjectName), "environment": ctxObj(a.EnvironmentID, a.Environment), "region": a.Region})
}

func (s *Server) allowLogin(remote, username string) bool {
	s.limMu.Lock()
	defer s.limMu.Unlock()
	key := remote + ":" + username
	now := time.Now()
	var kept []time.Time
	for _, t := range s.limiter[key] {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) >= 8 {
		s.limiter[key] = kept
		return false
	}
	s.limiter[key] = append(kept, now)
	return true
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("lc_session"); err == nil {
		_, _ = s.db.ExecContext(r.Context(), `update sessions set revoked_at=now() where token_hash=$1`, hashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: "lc_session", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	success(w, r, map[string]any{"loggedOut": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	success(w, r, map[string]any{
		"user":        userMap(*a),
		"account":     ctxObj(a.AccountID, a.AccountName),
		"project":     ctxObj(a.ProjectID, a.ProjectName),
		"environment": ctxObj(a.EnvironmentID, a.Environment),
		"region":      a.Region,
	})
}

func userMap(a Actor) map[string]any {
	return map[string]any{"id": a.UserID, "username": a.Username, "authType": a.AuthType}
}

func ctxObj(id, name string) map[string]any { return map[string]any{"id": id, "name": name} }

func (s *Server) evaluate(ctx context.Context, userID, action, resource string) (iam.Result, error) {
	policies, err := s.loadPolicies(ctx, userID)
	if err != nil {
		return iam.Result{}, err
	}
	return iam.Evaluate(policies, action, resource), nil
}

func (s *Server) loadPolicies(ctx context.Context, userID string) ([]iam.NamedPolicy, error) {
	rows, err := s.db.QueryContext(ctx, `
select p.id, p.name, p.document
from policies p
join user_policies up on up.policy_id=p.id
where up.user_id=$1 and p.status='ACTIVE'
union
select p.id, p.name, p.document
from policies p
join group_policies gp on gp.policy_id=p.id
join user_groups ug on ug.group_id=gp.group_id
where ug.user_id=$1 and p.status='ACTIVE'`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []iam.NamedPolicy
	for rows.Next() {
		var id, name string
		var raw []byte
		if err := rows.Scan(&id, &name, &raw); err != nil {
			return nil, err
		}
		p, err := iam.Parse(raw)
		if err != nil {
			continue
		}
		out = append(out, iam.NamedPolicy{ID: id, Name: name, Document: p})
	}
	return out, rows.Err()
}

func (s *Server) audit(ctx context.Context, actor *Actor, action, service, resourceType, resourceID, result, reason, sourceIP, rid string, metadata any) error {
	var account, project, envID, actorID any
	if actor != nil {
		account, project, envID, actorID = actor.AccountID, actor.ProjectID, actor.EnvironmentID, actor.UserID
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	_, err := s.db.ExecContext(ctx, `insert into audit_events (id,account_id,project_id,environment_id,actor_id,action,service,resource_type,resource_id,result,reason,source_ip,request_id,metadata)
values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		newID("audit"), account, project, envID, actorID, action, service, resourceType, resourceID, result, reason, sourceIP, rid, mustJSON(metadata))
	return err
}

func (s *Server) auditTx(ctx context.Context, tx *sql.Tx, actor *Actor, action, service, resourceType, resourceID, result, reason, sourceIP, rid string, metadata any) error {
	if metadata == nil {
		metadata = map[string]any{}
	}
	_, err := tx.ExecContext(ctx, `insert into audit_events (id,account_id,project_id,environment_id,actor_id,action,service,resource_type,resource_id,result,reason,source_ip,request_id,metadata)
values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		newID("audit"), actor.AccountID, actor.ProjectID, actor.EnvironmentID, actor.UserID, action, service, resourceType, resourceID, result, reason, sourceIP, rid, mustJSON(metadata))
	return err
}

func (s *Server) providerCapabilities(w http.ResponseWriter, r *http.Request) {
	rows, err := s.queries.ListProviderCapabilities(r.Context())
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list provider capabilities", nil)
		return
	}
	var providers []map[string]any
	for _, row := range rows {
		enabled, healthy, version, reason := row.Enabled, row.Healthy, row.Version, row.Reason
		if row.Name == "docker" {
			cap := s.dockerCapability(r.Context())
			enabled = cap.Enabled
			healthy = cap.Healthy
			version = cap.Version
			reason = cap.Reason
		}
		providers = append(providers, map[string]any{
			"name":                row.Name,
			"enabled":             enabled,
			"healthy":             healthy,
			"version":             version,
			"reason":              reason,
			"requiredForServices": row.RequiredForServices,
		})
	}
	success(w, r, map[string]any{"providers": providers})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	limit, offset := limitOffset(r)
	rows, err := s.db.QueryContext(r.Context(), `
select u.id,u.username,u.status,u.created_at,u.last_activity_at,
       (select count(*) from user_groups ug where ug.user_id=u.id) as groups,
       (select count(*) from access_keys ak where ak.user_id=u.id and ak.deleted_at is null) as access_keys
from users u where u.account_id=$1 and u.deleted_at is null order by u.created_at desc limit $2 offset $3`, a.AccountID, limit, offset)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list users", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, username, status string
		var created time.Time
		var last sql.NullTime
		var groups, keys int
		_ = rows.Scan(&id, &username, &status, &created, &last, &groups, &keys)
		items = append(items, map[string]any{"id": id, "username": username, "status": status, "createdAt": created, "lastActivityAt": timeOrNil(last), "groupCount": groups, "accessKeyCount": keys})
	}
	var total int
	_ = s.db.QueryRowContext(r.Context(), `select count(*) from users where account_id=$1 and deleted_at is null`, a.AccountID).Scan(&total)
	list(w, r, items, total)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" {
		s.validationAudit(r, "iam:CreateUser", "iam", "user", "", "username is required")
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "username is required", nil)
		return
	}
	var hash any
	if body.Password != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(body.Password), s.cfg.BcryptCost)
		if err != nil {
			s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to hash password", nil)
			return
		}
		hash = string(h)
	}
	id := newID("user")
	_, err := s.db.ExecContext(r.Context(), `insert into users (id,account_id,username,password_hash) values ($1,$2,$3,$4)`, id, a.AccountID, body.Username, hash)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "User already exists or could not be created", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:CreateUser", "iam", "user", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	created(w, r, map[string]any{"id": id, "username": body.Username, "status": StatusActive})
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	var username, status string
	var created time.Time
	err := s.db.QueryRowContext(r.Context(), `select username,status,created_at from users where id=$1 and account_id=$2 and deleted_at is null`, id, a.AccountID).Scan(&username, &status, &created)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "User not found", nil)
		return
	}
	success(w, r, map[string]any{"id": id, "username": username, "status": status, "createdAt": created})
}

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,description,status,created_at,(select count(*) from user_groups ug where ug.group_id=g.id) from groups g where account_id=$1 and deleted_at is null order by created_at desc`, a.AccountID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list groups", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, desc, status string
		var created time.Time
		var members int
		_ = rows.Scan(&id, &name, &desc, &status, &created, &members)
		items = append(items, map[string]any{"id": id, "name": name, "description": desc, "status": status, "createdAt": created, "memberCount": members})
	}
	list(w, r, items, len(items))
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		s.validationAudit(r, "iam:CreateGroup", "iam", "group", "", "name is required")
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "name is required", nil)
		return
	}
	id := newID("group")
	_, err := s.db.ExecContext(r.Context(), `insert into groups (id,account_id,name,description) values ($1,$2,$3,$4)`, id, a.AccountID, body.Name, body.Description)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Group already exists or could not be created", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:CreateGroup", "iam", "group", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	created(w, r, map[string]any{"id": id, "name": body.Name, "description": body.Description, "status": StatusActive})
}

func (s *Server) listGroupUsers(w http.ResponseWriter, r *http.Request) {
	groupID := chi.URLParam(r, "id")
	rows, err := s.db.QueryContext(r.Context(), `select u.id,u.username,u.status,u.created_at from users u join user_groups ug on ug.user_id=u.id where ug.group_id=$1 order by u.username`, groupID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list group users", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, username, status string
		var created time.Time
		_ = rows.Scan(&id, &username, &status, &created)
		items = append(items, map[string]any{"id": id, "username": username, "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) addUserToGroup(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		UserID string `json:"userId"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	groupID := chi.URLParam(r, "id")
	if body.UserID == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "userId is required", nil)
		return
	}
	_, err := s.db.ExecContext(r.Context(), `insert into user_groups (user_id,group_id) values ($1,$2) on conflict do nothing`, body.UserID, groupID)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "User or group not found", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:AddUserToGroup", "iam", "group", groupID, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"userId": body.UserID})
	success(w, r, map[string]any{"groupId": groupID, "userId": body.UserID, "attached": true})
}

func (s *Server) removeUserFromGroup(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	groupID := chi.URLParam(r, "id")
	userID := chi.URLParam(r, "user_id")
	_, err := s.db.ExecContext(r.Context(), `delete from user_groups where user_id=$1 and group_id=$2`, userID, groupID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to remove user from group", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:RemoveUserFromGroup", "iam", "group", groupID, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"userId": userID})
	deleted(w, r, userID)
}

func (s *Server) listPolicies(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,document,status,created_at from policies where account_id=$1 and deleted_at is null order by created_at desc`, a.AccountID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list policies", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, status string
		var doc []byte
		var created time.Time
		_ = rows.Scan(&id, &name, &doc, &status, &created)
		var parsed any
		_ = json.Unmarshal(doc, &parsed)
		items = append(items, map[string]any{"id": id, "name": name, "document": parsed, "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) createPolicy(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Name     string          `json:"name"`
		Document json.RawMessage `json:"document"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if strings.TrimSpace(body.Name) == "" || len(body.Document) == 0 {
		s.validationAudit(r, "iam:CreatePolicy", "iam", "policy", "", "name and document are required")
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "name and document are required", nil)
		return
	}
	if _, err := iam.Parse(body.Document); err != nil {
		s.validationAudit(r, "iam:CreatePolicy", "iam", "policy", "", err.Error())
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid IAM policy", map[string]any{"reason": err.Error()})
		return
	}
	id := newID("policy")
	_, err := s.db.ExecContext(r.Context(), `insert into policies (id,account_id,name,document) values ($1,$2,$3,$4)`, id, a.AccountID, body.Name, []byte(body.Document))
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Policy already exists or could not be created", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:CreatePolicy", "iam", "policy", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	created(w, r, map[string]any{"id": id, "name": body.Name, "document": json.RawMessage(body.Document), "status": StatusActive})
}

func (s *Server) attachPolicy(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		PolicyID      string `json:"policyId"`
		PrincipalType string `json:"principalType"`
		PrincipalID   string `json:"principalId"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	var err error
	switch body.PrincipalType {
	case "user":
		_, err = s.db.ExecContext(r.Context(), `insert into user_policies (user_id,policy_id) values ($1,$2) on conflict do nothing`, body.PrincipalID, body.PolicyID)
	case "group":
		_, err = s.db.ExecContext(r.Context(), `insert into group_policies (group_id,policy_id) values ($1,$2) on conflict do nothing`, body.PrincipalID, body.PolicyID)
	default:
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "principalType must be user or group", nil)
		return
	}
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Policy or principal not found", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:AttachPolicy", "iam", "policy", body.PolicyID, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"principalType": body.PrincipalType, "principalId": body.PrincipalID})
	success(w, r, map[string]any{"policyId": body.PolicyID, "principalType": body.PrincipalType, "principalId": body.PrincipalID, "attached": true})
}

func (s *Server) createAccessKey(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		UserID string `json:"userId"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.UserID == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "userId is required", nil)
		return
	}
	secret := randomSecret()
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), s.cfg.BcryptCost)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to hash access key secret", nil)
		return
	}
	id := newID("accesskey")
	_, err = s.db.ExecContext(r.Context(), `insert into access_keys (id,user_id,account_id,secret_hash) values ($1,$2,$3,$4)`, id, body.UserID, a.AccountID, string(hash))
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "User not found", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:CreateAccessKey", "iam", "access_key", id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"userId": body.UserID})
	created(w, r, map[string]any{"id": id, "accessKeyId": id, "secretAccessKey": secret, "status": StatusActive, "secretShownOnce": true})
}

func (s *Server) listAccessKeys(w http.ResponseWriter, r *http.Request) {
	userID := chi.URLParam(r, "id")
	rows, err := s.db.QueryContext(r.Context(), `select id,status,created_at,last_used_at from access_keys where user_id=$1 and deleted_at is null order by created_at desc`, userID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list access keys", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, status string
		var created time.Time
		var last sql.NullTime
		_ = rows.Scan(&id, &status, &created, &last)
		items = append(items, map[string]any{"id": id, "accessKeyId": id, "status": status, "createdAt": created, "lastUsedAt": timeOrNil(last)})
	}
	list(w, r, items, len(items))
}

func (s *Server) disableAccessKey(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	_, err := s.db.ExecContext(r.Context(), `update access_keys set status='DISABLED' where id=$1 and account_id=$2 and deleted_at is null`, id, a.AccountID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to disable access key", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:DisableAccessKey", "iam", "access_key", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	success(w, r, map[string]any{"id": id, "status": "DISABLED"})
}

func (s *Server) deleteAccessKey(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	_, err := s.db.ExecContext(r.Context(), `update access_keys set status='DELETED', deleted_at=now() where id=$1 and account_id=$2 and deleted_at is null`, id, a.AccountID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to delete access key", nil)
		return
	}
	_ = s.audit(r.Context(), a, "iam:DeleteAccessKey", "iam", "access_key", id, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	deleted(w, r, id)
}

func (s *Server) simulatePolicy(w http.ResponseWriter, r *http.Request) {
	type req struct {
		UserID   string `json:"userId"`
		Action   string `json:"action"`
		Resource string `json:"resource"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.Resource == "" {
		body.Resource = "*"
	}
	result, err := s.evaluate(r.Context(), body.UserID, body.Action, body.Resource)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to simulate policy", nil)
		return
	}
	success(w, r, result)
}

func (s *Server) validationAudit(r *http.Request, action, service, resourceType, resourceID, reason string) {
	if a := actorFrom(r); a != nil {
		_ = s.audit(r.Context(), a, action, service, resourceType, resourceID, "FAILED", reason, r.RemoteAddr, requestID(r), nil)
	}
}

func timeOrNil(t sql.NullTime) any {
	if t.Valid {
		return t.Time
	}
	return nil
}

type resource struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	AccountID   string          `json:"accountId"`
	ProjectID   string          `json:"projectId"`
	EnvID       string          `json:"environmentId"`
	Region      string          `json:"region"`
	Status      string          `json:"status"`
	DesiredSpec json.RawMessage `json:"desiredSpec"`
	ActualState json.RawMessage `json:"actualState"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
	Tags        json.RawMessage `json:"tags"`
}

func (s *Server) checkQuota(ctx context.Context, a *Actor, resourceType string) error {
	var limit int
	err := s.db.QueryRowContext(ctx, `select quota_limit from quotas where project_id=$1 and environment_id=$2 and region=$3 and resource_type=$4`, a.ProjectID, a.EnvironmentID, a.Region, resourceType).Scan(&limit)
	if err != nil {
		return nil
	}
	used := s.currentUsage(ctx, a, resourceType)
	if used >= limit {
		return fmt.Errorf("quota %s exceeded: %d/%d", resourceType, used, limit)
	}
	return nil
}

func (s *Server) currentUsage(ctx context.Context, a *Actor, resourceType string) int {
	switch resourceType {
	case "instance":
		return s.countInstances(ctx, a)
	case "compute_vcpu":
		return int(math.Ceil(s.sumInstanceCPU(ctx, a)))
	case "compute_memory_mb":
		return s.sumInstanceMemory(ctx, a)
	case "public_endpoint":
		return s.countPublicEndpoints(ctx, a)
	case "compute_max_single_instance_memory_mb", "compute_max_single_instance_cpu":
		return 0
	}
	table := map[string]string{
		"vpc":                 "vpcs",
		"subnet":              "subnets",
		"route_table":         "route_tables",
		"route":               "routes",
		"internet_gateway":    "internet_gateways",
		"security_group":      "security_groups",
		"security_group_rule": "security_group_rules",
		"iac_stack":           "iac_stacks",
	}[resourceType]
	if table == "" {
		return 0
	}
	var count int
	q := fmt.Sprintf(`select count(*) from %s where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null and status not in ('DELETED','FAILED','RECONCILE_FAILED')`, table)
	_ = s.db.QueryRowContext(ctx, q, a.ProjectID, a.EnvironmentID, a.Region).Scan(&count)
	return count
}

func (s *Server) enqueueJob(ctx context.Context, tx *sql.Tx, a *Actor, resourceType, resourceID, op, rid string) (string, error) {
	jobID := newID("job")
	_, err := tx.ExecContext(ctx, `insert into reconcile_jobs (id,account_id,project_id,environment_id,region,resource_type,resource_id,operation,status,request_id) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		jobID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, resourceType, resourceID, op, JobPending, rid)
	return jobID, err
}

func (s *Server) reconcileJob(ctx context.Context, jobID string) {
	var rt, id, op string
	if err := s.db.QueryRowContext(ctx, `select resource_type,resource_id,operation from reconcile_jobs where id=$1`, jobID).Scan(&rt, &id, &op); err != nil {
		return
	}
	if rt == "instance" {
		s.reconcileComputeJob(ctx, jobID, id, op)
		return
	}
	_, _ = s.db.ExecContext(ctx, `update reconcile_jobs set status=$1, attempts=attempts+1, updated_at=now() where id=$2`, JobRunning, jobID)
	table := map[string]string{
		"vpc": "vpcs", "subnet": "subnets", "route_table": "route_tables", "route": "routes",
		"route_table_association": "route_table_associations", "internet_gateway": "internet_gateways",
		"security_group": "security_groups", "security_group_rule": "security_group_rules", "iac_stack": "iac_stacks",
	}[rt]
	if table == "" {
		_, _ = s.db.ExecContext(ctx, `update reconcile_jobs set status=$1,last_error=$2,updated_at=now() where id=$3`, JobFailed, "unknown resource type", jobID)
		return
	}
	if op == "delete" {
		_, _ = s.db.ExecContext(ctx, fmt.Sprintf(`update %s set status='DELETED', deleted_at=now(), updated_at=now(), actual_state=desired_spec where id=$1`, table), id)
	} else {
		_, _ = s.db.ExecContext(ctx, fmt.Sprintf(`update %s set status='ACTIVE', updated_at=now(), actual_state=desired_spec where id=$1 and deleted_at is null`, table), id)
	}
	_, _ = s.db.ExecContext(ctx, `update reconcile_jobs set status=$1, updated_at=now() where id=$2`, JobSucceeded, jobID)
	if rt == "subnet" || rt == "route" || rt == "route_table_association" || rt == "internet_gateway" {
		_ = s.refreshPublicReady(ctx, "")
	}
}

func (s *Server) getReconcileJob(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	row := s.db.QueryRowContext(r.Context(), `select id,resource_type,resource_id,status,attempts,last_error,created_at,updated_at from reconcile_jobs where id=$1 and project_id=$2`, id, a.ProjectID)
	var out struct {
		ID           string    `json:"id"`
		ResourceType string    `json:"resourceType"`
		ResourceID   string    `json:"resourceId"`
		Status       string    `json:"status"`
		Attempts     int       `json:"attempts"`
		LastError    string    `json:"lastError"`
		CreatedAt    time.Time `json:"createdAt"`
		UpdatedAt    time.Time `json:"updatedAt"`
	}
	if err := row.Scan(&out.ID, &out.ResourceType, &out.ResourceID, &out.Status, &out.Attempts, &out.LastError, &out.CreatedAt, &out.UpdatedAt); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Reconcile job not found", nil)
		return
	}
	success(w, r, out)
}

func parsePrefix(cidr string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(cidr)
	if err != nil || !p.IsValid() {
		return netip.Prefix{}, fmt.Errorf("invalid CIDR")
	}
	return p.Masked(), nil
}

func overlaps(a, b netip.Prefix) bool {
	return a.Contains(b.Addr()) || b.Contains(a.Addr())
}

func (s *Server) cidrOverlaps(ctx context.Context, targetCIDR, query string, args ...any) (bool, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	target, _ := parsePrefix(targetCIDR)
	for rows.Next() {
		var cidr string
		if err := rows.Scan(&cidr); err != nil {
			return false, err
		}
		p, err := parsePrefix(cidr)
		if err == nil && overlaps(target, p) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Server) listVpcs(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select v.id,v.name,v.cidr,v.status,v.created_at,(select count(*) from subnets s where s.vpc_id=v.id and s.deleted_at is null),(select count(*) from route_tables rt where rt.vpc_id=v.id and rt.deleted_at is null) from vpcs v where v.project_id=$1 and v.environment_id=$2 and v.region=$3 and v.deleted_at is null order by v.created_at desc`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list VPCs", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, cidr, status string
		var created time.Time
		var subnets, rts int
		_ = rows.Scan(&id, &name, &cidr, &status, &created, &subnets, &rts)
		items = append(items, map[string]any{"id": id, "name": name, "cidr": cidr, "status": status, "createdAt": created, "subnetCount": subnets, "routeTableCount": rts})
	}
	list(w, r, items, len(items))
}

func (s *Server) createVpc(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Name string            `json:"name"`
		CIDR string            `json:"cidr"`
		Tags map[string]string `json:"tags"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	prefix, err := parsePrefix(body.CIDR)
	if body.Name == "" || err != nil {
		s.validationAudit(r, "vpc:CreateVpc", "vpc", "vpc", "", "name and valid cidr are required")
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "name and valid cidr are required", nil)
		return
	}
	if err := s.checkQuota(r.Context(), a, "vpc"); err != nil {
		_ = s.audit(r.Context(), a, "vpc:CreateVpc", "vpc", "vpc", "", "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	overlap, err := s.cidrOverlaps(r.Context(), prefix.String(), `select cidr from vpcs where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null and status <> 'DELETED'`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil || overlap {
		s.validationAudit(r, "vpc:CreateVpc", "vpc", "vpc", "", "VPC CIDR overlaps existing VPC")
		s.fail(w, r, http.StatusConflict, "CONFLICT", "VPC CIDR overlaps existing VPC in this project/environment/region", nil)
		return
	}
	id := newID("vpc")
	spec := map[string]any{"name": body.Name, "cidr": prefix.String(), "tags": body.Tags}
	jobID, err := s.insertResource(r, a, "vpc:CreateVpc", "vpc", "vpc", id, `insert into vpcs (id,name,account_id,project_id,environment_id,region,cidr,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		id, body.Name, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, prefix.String(), StatusCreating, mustJSON(spec), a.UserID, mustJSON(emptyMap(body.Tags)))
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	created(w, r, map[string]any{"id": id, "name": body.Name, "cidr": prefix.String(), "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) getVpc(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	row := s.db.QueryRowContext(r.Context(), `select id,name,cidr,status,desired_spec,actual_state,created_at,updated_at,tags from vpcs where id=$1 and project_id=$2 and deleted_at is null`, id, a.ProjectID)
	var out resource
	var cidr string
	if err := row.Scan(&out.ID, &out.Name, &cidr, &out.Status, &out.DesiredSpec, &out.ActualState, &out.CreatedAt, &out.UpdatedAt, &out.Tags); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "VPC not found", nil)
		return
	}
	success(w, r, map[string]any{"id": out.ID, "name": out.Name, "cidr": cidr, "status": out.Status, "desiredSpec": rawJSON(out.DesiredSpec), "actualState": rawJSON(out.ActualState), "createdAt": out.CreatedAt, "updatedAt": out.UpdatedAt, "tags": rawJSON(out.Tags)})
}

func (s *Server) deleteVpc(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if s.existsAny(r.Context(), `select 1 from subnets where vpc_id=$1 and deleted_at is null and status <> 'DELETED'`, id) ||
		s.existsAny(r.Context(), `select 1 from route_tables where vpc_id=$1 and deleted_at is null and status <> 'DELETED'`, id) ||
		s.existsAny(r.Context(), `select 1 from security_groups where vpc_id=$1 and deleted_at is null and status <> 'DELETED'`, id) ||
		s.existsAny(r.Context(), `select 1 from internet_gateways where vpc_id=$1 and deleted_at is null and status <> 'DELETED'`, id) {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Cannot delete VPC while dependencies exist", nil)
		return
	}
	jobID, err := s.markDeleting(r, a, "vpc:DeleteVpc", "vpc", "vpc", "vpcs", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	deleted(w, r, id)
}

func emptyMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func rawJSON(b json.RawMessage) any {
	if len(b) == 0 {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return map[string]any{}
	}
	return v
}

func (s *Server) insertResource(r *http.Request, a *Actor, action, service, resourceType, id, insertSQL string, args ...any) (string, error) {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(r.Context(), insertSQL, args...); err != nil {
		return "", err
	}
	_, _ = tx.ExecContext(r.Context(), `insert into usage_records (id,account_id,project_id,environment_id,region,resource_type,resource_id,delta,reason,request_id) values ($1,$2,$3,$4,$5,$6,$7,1,'create',$8)`,
		newID("usage"), a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, resourceType, id, requestID(r))
	if price, ok := monthlyPrices[resourceType]; ok {
		_, _ = tx.ExecContext(r.Context(), `insert into cost_records (id,account_id,project_id,environment_id,region,resource_type,resource_id,monthly_cost) values ($1,$2,$3,$4,$5,$6,$7,$8)`,
			newID("cost"), a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, resourceType, id, price)
	}
	jobID, err := s.enqueueJob(r.Context(), tx, a, resourceType, id, "create", requestID(r))
	if err != nil {
		return "", err
	}
	if err := s.auditTx(r.Context(), tx, a, action, service, resourceType, id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"reconcileJobId": jobID}); err != nil {
		return "", err
	}
	return jobID, tx.Commit()
}

func (s *Server) markDeleting(r *http.Request, a *Actor, action, service, resourceType, table, id string) (string, error) {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(r.Context(), fmt.Sprintf(`update %s set status='DELETING', updated_at=now() where id=$1 and project_id=$2 and deleted_at is null and status <> 'DELETED'`, table), id, a.ProjectID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", fmt.Errorf("%s not found", resourceType)
	}
	_, _ = tx.ExecContext(r.Context(), `insert into usage_records (id,account_id,project_id,environment_id,region,resource_type,resource_id,delta,reason,request_id) values ($1,$2,$3,$4,$5,$6,$7,-1,'delete',$8)`,
		newID("usage"), a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, resourceType, id, requestID(r))
	jobID, err := s.enqueueJob(r.Context(), tx, a, resourceType, id, "delete", requestID(r))
	if err != nil {
		return "", err
	}
	if err := s.auditTx(r.Context(), tx, a, action, service, resourceType, id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"reconcileJobId": jobID}); err != nil {
		return "", err
	}
	return jobID, tx.Commit()
}

func (s *Server) existsAny(ctx context.Context, query string, args ...any) bool {
	var x int
	return s.db.QueryRowContext(ctx, query, args...).Scan(&x) == nil
}

func (s *Server) listSubnets(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select s.id,s.name,s.vpc_id,v.name,s.cidr,s.availability_zone,s.public,s.public_ready,s.route_table_id,s.status,s.created_at from subnets s join vpcs v on v.id=s.vpc_id where s.project_id=$1 and s.environment_id=$2 and s.region=$3 and s.deleted_at is null order by s.created_at desc`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list subnets", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, vpcID, vpcName, cidr, az, status string
		var public, ready bool
		var rt sql.NullString
		var created time.Time
		_ = rows.Scan(&id, &name, &vpcID, &vpcName, &cidr, &az, &public, &ready, &rt, &status, &created)
		items = append(items, map[string]any{"id": id, "name": name, "vpcId": vpcID, "vpcName": vpcName, "cidr": cidr, "availabilityZone": az, "public": public, "publicReady": ready, "routeTableId": stringOrNil(rt), "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) createSubnet(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Name             string            `json:"name"`
		VpcID            string            `json:"vpcId"`
		CIDR             string            `json:"cidr"`
		AvailabilityZone string            `json:"availabilityZone"`
		Public           *bool             `json:"public"`
		Tags             map[string]string `json:"tags"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.AvailabilityZone == "" {
		body.AvailabilityZone = a.Region + "a"
	}
	subnetCIDR, err := parsePrefix(body.CIDR)
	if body.Name == "" || body.VpcID == "" || body.Public == nil || err != nil {
		s.validationAudit(r, "vpc:CreateSubnet", "vpc", "subnet", "", "name, vpcId, public, and valid cidr are required")
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "name, vpcId, public, and valid cidr are required", nil)
		return
	}
	var vpcCIDR string
	if err := s.db.QueryRowContext(r.Context(), `select cidr from vpcs where id=$1 and project_id=$2 and deleted_at is null`, body.VpcID, a.ProjectID).Scan(&vpcCIDR); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "VPC not found", nil)
		return
	}
	vpcPrefix, _ := parsePrefix(vpcCIDR)
	if !vpcPrefix.Contains(subnetCIDR.Addr()) || !vpcPrefix.Contains(lastAddr(subnetCIDR)) {
		s.validationAudit(r, "vpc:CreateSubnet", "vpc", "subnet", "", "subnet CIDR must be inside VPC CIDR")
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "subnet CIDR must be inside VPC CIDR", nil)
		return
	}
	overlap, _ := s.cidrOverlaps(r.Context(), subnetCIDR.String(), `select cidr from subnets where vpc_id=$1 and deleted_at is null and status <> 'DELETED'`, body.VpcID)
	if overlap {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Subnet CIDR overlaps existing subnet in this VPC", nil)
		return
	}
	if err := s.checkQuota(r.Context(), a, "subnet"); err != nil {
		_ = s.audit(r.Context(), a, "vpc:CreateSubnet", "vpc", "subnet", "", "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	id := newID("subnet")
	spec := map[string]any{"name": body.Name, "vpcId": body.VpcID, "cidr": subnetCIDR.String(), "availabilityZone": body.AvailabilityZone, "public": *body.Public, "tags": body.Tags}
	jobID, err := s.insertResource(r, a, "vpc:CreateSubnet", "vpc", "subnet", id, `insert into subnets (id,name,vpc_id,account_id,project_id,environment_id,region,cidr,availability_zone,public,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		id, body.Name, body.VpcID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, subnetCIDR.String(), body.AvailabilityZone, *body.Public, StatusCreating, mustJSON(spec), a.UserID, mustJSON(emptyMap(body.Tags)))
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	created(w, r, map[string]any{"id": id, "name": body.Name, "vpcId": body.VpcID, "cidr": subnetCIDR.String(), "public": *body.Public, "publicReady": false, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) getSubnet(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	var name, vpcID, cidr, az, status string
	var public, ready bool
	var rt sql.NullString
	var created time.Time
	err := s.db.QueryRowContext(r.Context(), `select id,name,vpc_id,cidr,availability_zone,public,public_ready,route_table_id,status,created_at from subnets where id=$1 and project_id=$2 and deleted_at is null`, id, a.ProjectID).Scan(&id, &name, &vpcID, &cidr, &az, &public, &ready, &rt, &status, &created)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Subnet not found", nil)
		return
	}
	success(w, r, map[string]any{"id": id, "name": name, "vpcId": vpcID, "cidr": cidr, "availabilityZone": az, "public": public, "publicReady": ready, "routeTableId": stringOrNil(rt), "status": status, "createdAt": created})
}

func (s *Server) deleteSubnet(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if s.existsAny(r.Context(), `select 1 from route_table_associations where subnet_id=$1 and deleted_at is null and status <> 'DELETED'`, id) {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Cannot delete subnet while route table association exists", nil)
		return
	}
	jobID, err := s.markDeleting(r, a, "vpc:DeleteSubnet", "vpc", "subnet", "subnets", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	deleted(w, r, id)
}

func lastAddr(p netip.Prefix) netip.Addr {
	addr := p.Masked().Addr()
	b := addr.As16()
	bits := p.Bits()
	total := 128
	if addr.Is4() {
		total = 32
	}
	hostBits := total - bits
	if hostBits <= 0 {
		return addr
	}
	if addr.Is4() {
		v := uint32(b[12])<<24 | uint32(b[13])<<16 | uint32(b[14])<<8 | uint32(b[15])
		v += uint32(math.Pow(2, float64(hostBits))) - 1
		return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
	}
	return addr
}

func stringOrNil(v sql.NullString) any {
	if v.Valid {
		return v.String
	}
	return nil
}

func (s *Server) listRouteTables(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,vpc_id,status,created_at from route_tables where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null order by created_at desc`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list route tables", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, vpcID, status string
		var created time.Time
		_ = rows.Scan(&id, &name, &vpcID, &status, &created)
		items = append(items, map[string]any{"id": id, "name": name, "vpcId": vpcID, "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) createRouteTable(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct{ Name, VpcID string }
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.Name == "" || body.VpcID == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "name and vpcId are required", nil)
		return
	}
	if !s.ownsVpc(r.Context(), a, body.VpcID) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "VPC not found", nil)
		return
	}
	if err := s.checkQuota(r.Context(), a, "route_table"); err != nil {
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	id := newID("rtb")
	spec := map[string]any{"name": body.Name, "vpcId": body.VpcID}
	jobID, err := s.insertResource(r, a, "vpc:CreateRouteTable", "vpc", "route_table", id, `insert into route_tables (id,name,vpc_id,account_id,project_id,environment_id,region,status,desired_spec,created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		id, body.Name, body.VpcID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(spec), a.UserID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	created(w, r, map[string]any{"id": id, "name": body.Name, "vpcId": body.VpcID, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) deleteRouteTable(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if s.existsAny(r.Context(), `select 1 from route_table_associations where route_table_id=$1 and deleted_at is null and status <> 'DELETED'`, id) {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Cannot delete route table while associated with subnet", nil)
		return
	}
	jobID, err := s.markDeleting(r, a, "vpc:DeleteRouteTable", "vpc", "route_table", "route_tables", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	deleted(w, r, id)
}

func (s *Server) ownsVpc(ctx context.Context, a *Actor, vpcID string) bool {
	return s.existsAny(ctx, `select 1 from vpcs where id=$1 and project_id=$2 and deleted_at is null`, vpcID, a.ProjectID)
}

func (s *Server) listRoutes(w http.ResponseWriter, r *http.Request) {
	rtID := chi.URLParam(r, "id")
	rows, err := s.db.QueryContext(r.Context(), `select id,name,destination_cidr,target_type,target_id,status,created_at from routes where route_table_id=$1 and deleted_at is null order by created_at`, rtID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list routes", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, dest, targetType, targetID, status string
		var created time.Time
		_ = rows.Scan(&id, &name, &dest, &targetType, &targetID, &status, &created)
		items = append(items, map[string]any{"id": id, "name": name, "destinationCidr": dest, "targetType": targetType, "targetId": targetID, "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) createRoute(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rtID := chi.URLParam(r, "id")
	type req struct {
		Name            string `json:"name"`
		DestinationCIDR string `json:"destinationCidr"`
		Destination     string `json:"destination"`
		TargetType      string `json:"targetType"`
		TargetID        string `json:"targetId"`
		Target          string `json:"target"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	dest := body.DestinationCIDR
	if dest == "" {
		dest = body.Destination
	}
	target := body.TargetID
	if target == "" {
		target = body.Target
	}
	if _, err := parsePrefix(dest); err != nil || body.TargetType == "" || target == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "destinationCidr, targetType and targetId are required", nil)
		return
	}
	var vpcID string
	if err := s.db.QueryRowContext(r.Context(), `select vpc_id from route_tables where id=$1 and project_id=$2 and deleted_at is null`, rtID, a.ProjectID).Scan(&vpcID); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Route table not found", nil)
		return
	}
	switch body.TargetType {
	case "local":
	case "internet_gateway":
		var attachedVpc string
		if err := s.db.QueryRowContext(r.Context(), `select vpc_id from internet_gateways where id=$1 and deleted_at is null and status <> 'DELETED'`, target).Scan(&attachedVpc); err != nil || attachedVpc != vpcID {
			s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "internet gateway target must be attached to the same VPC", nil)
			return
		}
	case "nat_gateway_simulated":
	default:
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "invalid targetType", nil)
		return
	}
	if err := s.checkQuota(r.Context(), a, "route"); err != nil {
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	id := newID("route")
	if body.Name == "" {
		body.Name = id
	}
	spec := map[string]any{"name": body.Name, "routeTableId": rtID, "destinationCidr": dest, "targetType": body.TargetType, "targetId": target}
	jobID, err := s.insertResource(r, a, "vpc:CreateRoute", "vpc", "route", id, `insert into routes (id,name,route_table_id,account_id,project_id,environment_id,region,destination_cidr,target_type,target_id,status,desired_spec,created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		id, body.Name, rtID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, dest, body.TargetType, target, StatusCreating, mustJSON(spec), a.UserID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Route already exists or could not be created", nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	_ = s.refreshPublicReady(r.Context(), vpcID)
	created(w, r, map[string]any{"id": id, "routeTableId": rtID, "destinationCidr": dest, "targetType": body.TargetType, "targetId": target, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) deleteRoute(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rtID := chi.URLParam(r, "id")
	id := chi.URLParam(r, "route_id")
	if !s.existsAny(r.Context(), `select 1 from routes where id=$1 and route_table_id=$2 and project_id=$3 and deleted_at is null`, id, rtID, a.ProjectID) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Route not found", nil)
		return
	}
	jobID, err := s.markDeleting(r, a, "vpc:DeleteRoute", "vpc", "route", "routes", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	_ = s.refreshPublicReady(r.Context(), "")
	deleted(w, r, id)
}

func (s *Server) associateRouteTable(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		RouteTableID string `json:"routeTableId"`
		SubnetID     string `json:"subnetId"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	var rtVpc, subnetVpc string
	if err := s.db.QueryRowContext(r.Context(), `select vpc_id from route_tables where id=$1 and project_id=$2 and deleted_at is null`, body.RouteTableID, a.ProjectID).Scan(&rtVpc); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Route table not found", nil)
		return
	}
	if err := s.db.QueryRowContext(r.Context(), `select vpc_id from subnets where id=$1 and project_id=$2 and deleted_at is null`, body.SubnetID, a.ProjectID).Scan(&subnetVpc); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Subnet not found", nil)
		return
	}
	if rtVpc != subnetVpc {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Route table and subnet must belong to same VPC", nil)
		return
	}
	id := newID("rta")
	spec := map[string]any{"routeTableId": body.RouteTableID, "subnetId": body.SubnetID}
	jobID, err := s.insertResource(r, a, "vpc:AssociateRouteTable", "vpc", "route_table_association", id, `insert into route_table_associations (id,route_table_id,subnet_id,account_id,project_id,environment_id,region,status,desired_spec,created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		id, body.RouteTableID, body.SubnetID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(spec), a.UserID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Subnet already has an active route table association", nil)
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `update subnets set route_table_id=$1 where id=$2`, body.RouteTableID, body.SubnetID)
	s.reconcileJob(r.Context(), jobID)
	_ = s.refreshPublicReady(r.Context(), rtVpc)
	created(w, r, map[string]any{"id": id, "routeTableId": body.RouteTableID, "subnetId": body.SubnetID, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) disassociateRouteTable(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	var subnetID string
	_ = s.db.QueryRowContext(r.Context(), `select subnet_id from route_table_associations where id=$1`, id).Scan(&subnetID)
	jobID, err := s.markDeleting(r, a, "vpc:DisassociateRouteTable", "vpc", "route_table_association", "route_table_associations", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `update subnets set route_table_id=null, public_ready=false where id=$1`, subnetID)
	s.reconcileJob(r.Context(), jobID)
	deleted(w, r, id)
}

func (s *Server) listInternetGateways(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,vpc_id,status,created_at from internet_gateways where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null order by created_at desc`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list internet gateways", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, status string
		var vpc sql.NullString
		var created time.Time
		_ = rows.Scan(&id, &name, &vpc, &status, &created)
		items = append(items, map[string]any{"id": id, "name": name, "vpcId": stringOrNil(vpc), "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) createInternetGateway(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct{ Name string }
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.Name == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "name is required", nil)
		return
	}
	if err := s.checkQuota(r.Context(), a, "internet_gateway"); err != nil {
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	id := newID("igw")
	spec := map[string]any{"name": body.Name}
	jobID, err := s.insertResource(r, a, "vpc:CreateInternetGateway", "vpc", "internet_gateway", id, `insert into internet_gateways (id,name,account_id,project_id,environment_id,region,status,desired_spec,created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		id, body.Name, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(spec), a.UserID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	created(w, r, map[string]any{"id": id, "name": body.Name, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) attachInternetGateway(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		VpcID string `json:"vpcId"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if !s.ownsVpc(r.Context(), a, body.VpcID) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "VPC not found", nil)
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to attach internet gateway", nil)
		return
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(r.Context(), `update internet_gateways set vpc_id=$1, status=$2, desired_spec=jsonb_set(coalesce(desired_spec,'{}'::jsonb),'{vpcId}',to_jsonb($1::text)), updated_at=now() where id=$3 and project_id=$4 and deleted_at is null and (vpc_id is null or vpc_id=$1)`, body.VpcID, StatusUpdating, id, a.ProjectID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Internet gateway cannot be attached", nil)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Internet gateway cannot be attached", nil)
		return
	}
	jobID, err := s.enqueueJob(r.Context(), tx, a, "internet_gateway", id, "update", requestID(r))
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to enqueue reconcile job", nil)
		return
	}
	if err := s.auditTx(r.Context(), tx, a, "vpc:AttachInternetGateway", "vpc", "internet_gateway", id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"vpcId": body.VpcID, "reconcileJobId": jobID}); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to audit internet gateway attachment", nil)
		return
	}
	if err := tx.Commit(); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to attach internet gateway", nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	_ = s.refreshPublicReady(r.Context(), body.VpcID)
	success(w, r, map[string]any{"id": id, "vpcId": body.VpcID, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) detachInternetGateway(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if s.existsAny(r.Context(), `select 1 from routes where target_type='internet_gateway' and target_id=$1 and deleted_at is null and status <> 'DELETED'`, id) {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Cannot detach internet gateway while active routes point to it", nil)
		return
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to detach internet gateway", nil)
		return
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(r.Context(), `update internet_gateways set vpc_id=null, status=$1, desired_spec=coalesce(desired_spec,'{}'::jsonb) - 'vpcId', updated_at=now() where id=$2 and project_id=$3 and deleted_at is null`, StatusUpdating, id, a.ProjectID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to detach internet gateway", nil)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Internet gateway not found", nil)
		return
	}
	jobID, err := s.enqueueJob(r.Context(), tx, a, "internet_gateway", id, "update", requestID(r))
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to enqueue reconcile job", nil)
		return
	}
	if err := s.auditTx(r.Context(), tx, a, "vpc:DetachInternetGateway", "vpc", "internet_gateway", id, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"reconcileJobId": jobID}); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to audit internet gateway detach", nil)
		return
	}
	if err := tx.Commit(); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to detach internet gateway", nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	_ = s.refreshPublicReady(r.Context(), "")
	success(w, r, map[string]any{"id": id, "vpcId": nil, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) deleteInternetGateway(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if s.existsAny(r.Context(), `select 1 from internet_gateways where id=$1 and vpc_id is not null and deleted_at is null`, id) {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Cannot delete internet gateway while attached", nil)
		return
	}
	jobID, err := s.markDeleting(r, a, "vpc:DeleteInternetGateway", "vpc", "internet_gateway", "internet_gateways", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	deleted(w, r, id)
}

func (s *Server) refreshPublicReady(ctx context.Context, vpcID string) error {
	_, err := s.db.ExecContext(ctx, `
update subnets s set public_ready = (
  s.public = true and exists (
    select 1 from route_table_associations rta
    join routes r on r.route_table_id=rta.route_table_id
    join internet_gateways igw on igw.id=r.target_id
    where rta.subnet_id=s.id and rta.deleted_at is null and rta.status <> 'DELETED'
      and r.deleted_at is null and r.status <> 'DELETED'
      and r.destination_cidr='0.0.0.0/0' and r.target_type='internet_gateway'
      and igw.deleted_at is null and igw.vpc_id=s.vpc_id
  )
), updated_at=now()
where ($1='' or s.vpc_id=$1) and s.deleted_at is null`, vpcID)
	return err
}

func (s *Server) listSecurityGroups(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,description,vpc_id,status,created_at from security_groups where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null order by created_at desc`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list security groups", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, desc, vpcID, status string
		var created time.Time
		_ = rows.Scan(&id, &name, &desc, &vpcID, &status, &created)
		items = append(items, map[string]any{"id": id, "name": name, "description": desc, "vpcId": vpcID, "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) createSecurityGroup(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		VpcID       string `json:"vpcId"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.Name == "" || body.VpcID == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "name and vpcId are required", nil)
		return
	}
	if !s.ownsVpc(r.Context(), a, body.VpcID) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "VPC not found", nil)
		return
	}
	if err := s.checkQuota(r.Context(), a, "security_group"); err != nil {
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	id := newID("sg")
	spec := map[string]any{"name": body.Name, "description": body.Description, "vpcId": body.VpcID}
	jobID, err := s.insertResource(r, a, "vpc:CreateSecurityGroup", "vpc", "security_group", id, `insert into security_groups (id,name,description,vpc_id,account_id,project_id,environment_id,region,status,desired_spec,created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		id, body.Name, body.Description, body.VpcID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(spec), a.UserID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	created(w, r, map[string]any{"id": id, "name": body.Name, "description": body.Description, "vpcId": body.VpcID, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) getSecurityGroup(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	var name, desc, vpcID, status string
	var created time.Time
	err := s.db.QueryRowContext(r.Context(), `select name,description,vpc_id,status,created_at from security_groups where id=$1 and project_id=$2 and deleted_at is null`, id, a.ProjectID).Scan(&name, &desc, &vpcID, &status, &created)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Security group not found", nil)
		return
	}
	rows, _ := s.db.QueryContext(r.Context(), `select id,direction,protocol,from_port,to_port,source_cidr,destination_cidr,source_security_group_id,destination_security_group_id,description,status from security_group_rules where security_group_id=$1 and deleted_at is null order by created_at`, id)
	defer closeRows(rows)
	var rules []map[string]any
	for rows != nil && rows.Next() {
		var rid, dir, proto, descRule, rstatus string
		var fp, tp sql.NullInt64
		var src, dst, srcSG, dstSG sql.NullString
		_ = rows.Scan(&rid, &dir, &proto, &fp, &tp, &src, &dst, &srcSG, &dstSG, &descRule, &rstatus)
		rules = append(rules, map[string]any{"id": rid, "direction": dir, "protocol": proto, "fromPort": intOrNil(fp), "toPort": intOrNil(tp), "sourceCidr": stringOrNil(src), "destinationCidr": stringOrNil(dst), "sourceSecurityGroupId": stringOrNil(srcSG), "destinationSecurityGroupId": stringOrNil(dstSG), "description": descRule, "status": rstatus})
	}
	success(w, r, map[string]any{"id": id, "name": name, "description": desc, "vpcId": vpcID, "status": status, "createdAt": created, "rules": rules, "note": "V1 security groups are logical LocalCloud resources. Runtime NetworkPolicy enforcement is planned for Kubernetes provider."})
}

func (s *Server) deleteSecurityGroup(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	if s.existsAny(r.Context(), `select 1 from security_group_rules where (source_security_group_id=$1 or destination_security_group_id=$1) and deleted_at is null and status <> 'DELETED'`, id) {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Cannot delete security group while referenced by another security group rule", nil)
		return
	}
	if s.existsAny(r.Context(), `select 1 from security_group_rules where security_group_id=$1 and deleted_at is null and status <> 'DELETED'`, id) {
		s.fail(w, r, http.StatusConflict, "CONFLICT", "Cannot delete security group while it still has rules", nil)
		return
	}
	jobID, err := s.markDeleting(r, a, "vpc:DeleteSecurityGroup", "vpc", "security_group", "security_groups", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	deleted(w, r, id)
}

func (s *Server) createSecurityGroupRule(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	sgID := chi.URLParam(r, "id")
	type req struct {
		Direction                  string `json:"direction"`
		Protocol                   string `json:"protocol"`
		FromPort                   *int   `json:"fromPort"`
		ToPort                     *int   `json:"toPort"`
		SourceCIDR                 string `json:"sourceCidr"`
		Source                     string `json:"source"`
		DestinationCIDR            string `json:"destinationCidr"`
		SourceSecurityGroupID      string `json:"sourceSecurityGroupId"`
		SourceSecurityGroup        string `json:"sourceSecurityGroup"`
		DestinationSecurityGroupID string `json:"destinationSecurityGroupId"`
		Description                string `json:"description"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.SourceCIDR == "" {
		body.SourceCIDR = body.Source
	}
	if body.SourceSecurityGroupID == "" {
		body.SourceSecurityGroupID = body.SourceSecurityGroup
	}
	var vpcID string
	if err := s.db.QueryRowContext(r.Context(), `select vpc_id from security_groups where id=$1 and project_id=$2 and deleted_at is null`, sgID, a.ProjectID).Scan(&vpcID); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Security group not found", nil)
		return
	}
	if body.Direction != "inbound" && body.Direction != "outbound" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "direction must be inbound or outbound", nil)
		return
	}
	if body.Protocol != "tcp" && body.Protocol != "udp" && body.Protocol != "icmp" && body.Protocol != "all" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "protocol must be tcp, udp, icmp, or all", nil)
		return
	}
	if body.Protocol == "tcp" || body.Protocol == "udp" {
		if body.FromPort == nil || body.ToPort == nil || *body.FromPort < 0 || *body.ToPort > 65535 || *body.FromPort > *body.ToPort {
			s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "valid fromPort/toPort are required for tcp/udp", nil)
			return
		}
	}
	if body.SourceCIDR != "" {
		if _, err := parsePrefix(body.SourceCIDR); err != nil {
			s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "sourceCidr must be valid CIDR", nil)
			return
		}
	}
	refSG := body.SourceSecurityGroupID
	if refSG == "" {
		refSG = body.DestinationSecurityGroupID
	}
	if refSG != "" {
		var otherVpc string
		if err := s.db.QueryRowContext(r.Context(), `select vpc_id from security_groups where id=$1 and deleted_at is null`, refSG).Scan(&otherVpc); err != nil || otherVpc != vpcID {
			s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "security group references must be in the same VPC", nil)
			return
		}
	}
	if body.SourceCIDR == "" && body.DestinationCIDR == "" && body.SourceSecurityGroupID == "" && body.DestinationSecurityGroupID == "" {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "CIDR or security group reference is required", nil)
		return
	}
	if err := s.checkQuota(r.Context(), a, "security_group_rule"); err != nil {
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	id := newID("sgr")
	spec := map[string]any{"securityGroupId": sgID, "direction": body.Direction, "protocol": body.Protocol, "fromPort": body.FromPort, "toPort": body.ToPort, "sourceCidr": body.SourceCIDR, "destinationCidr": body.DestinationCIDR, "sourceSecurityGroupId": body.SourceSecurityGroupID, "destinationSecurityGroupId": body.DestinationSecurityGroupID, "description": body.Description}
	jobID, err := s.insertResource(r, a, "vpc:AuthorizeSecurityGroupRule", "vpc", "security_group_rule", id, `insert into security_group_rules (id,security_group_id,account_id,project_id,environment_id,region,direction,protocol,from_port,to_port,source_cidr,destination_cidr,source_security_group_id,destination_security_group_id,description,status,desired_spec,created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
		id, sgID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, body.Direction, body.Protocol, intPtrOrNil(body.FromPort), intPtrOrNil(body.ToPort), nullString(body.SourceCIDR), nullString(body.DestinationCIDR), nullString(body.SourceSecurityGroupID), nullString(body.DestinationSecurityGroupID), body.Description, StatusCreating, mustJSON(spec), a.UserID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	created(w, r, map[string]any{"id": id, "securityGroupId": sgID, "status": StatusActive, "reconcileJobId": jobID})
}

func (s *Server) deleteSecurityGroupRule(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	sgID := chi.URLParam(r, "id")
	id := chi.URLParam(r, "rule_id")
	if !s.existsAny(r.Context(), `select 1 from security_group_rules where id=$1 and security_group_id=$2 and project_id=$3 and deleted_at is null`, id, sgID, a.ProjectID) {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Security group rule not found", nil)
		return
	}
	jobID, err := s.markDeleting(r, a, "vpc:RevokeSecurityGroupRule", "vpc", "security_group_rule", "security_group_rules", id)
	if err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	deleted(w, r, id)
}

func intPtrOrNil(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func intOrNil(v sql.NullInt64) any {
	if v.Valid {
		return v.Int64
	}
	return nil
}

func closeRows(r *sql.Rows) {
	if r != nil {
		_ = r.Close()
	}
}

func (s *Server) networkTopology(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	vpcFilter := r.URL.Query().Get("vpc_id")
	nodes := []map[string]any{}
	edges := []map[string]any{}
	addRows := func(kind, query string, args ...any) {
		rows, err := s.db.QueryContext(r.Context(), query, args...)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id, name, status string
			_ = rows.Scan(&id, &name, &status)
			nodes = append(nodes, map[string]any{"id": id, "type": kind, "label": name, "status": status})
		}
	}
	whereVpc := ""
	args := []any{a.ProjectID, a.EnvironmentID, a.Region}
	if vpcFilter != "" {
		whereVpc = " and id='" + strings.ReplaceAll(vpcFilter, "'", "") + "'"
	}
	addRows("vpc", `select id,name,status from vpcs where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null`+whereVpc, args...)
	addRows("subnet", `select id,name,status from subnets where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null`, args...)
	addRows("route_table", `select id,name,status from route_tables where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null`, args...)
	addRows("internet_gateway", `select id,name,status from internet_gateways where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null`, args...)
	addRows("security_group", `select id,name,status from security_groups where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null`, args...)
	edgeRows, _ := s.db.QueryContext(r.Context(), `
select 'contains', vpc_id, id from subnets where project_id=$1 and deleted_at is null
union all select 'has_route_table', vpc_id, id from route_tables where project_id=$1 and deleted_at is null
union all select 'attached_to', id, vpc_id from internet_gateways where project_id=$1 and deleted_at is null and vpc_id is not null
union all select 'associated', subnet_id, route_table_id from route_table_associations where project_id=$1 and deleted_at is null
union all select 'targets', route_table_id, target_id from routes where project_id=$1 and deleted_at is null
union all select 'protects', vpc_id, id from security_groups where project_id=$1 and deleted_at is null`, a.ProjectID)
	defer closeRows(edgeRows)
	for edgeRows != nil && edgeRows.Next() {
		var label, from, to string
		_ = edgeRows.Scan(&label, &from, &to)
		if to != "" {
			edges = append(edges, map[string]any{"from": from, "to": to, "type": label})
		}
	}
	success(w, r, map[string]any{"nodes": nodes, "edges": edges})
}

var monthlyPrices = map[string]float64{
	"vpc": 0.00, "subnet": 0.05, "route_table": 0.05, "route": 0.01,
	"internet_gateway": 0.10, "security_group": 0.03, "security_group_rule": 0.005, "iac_stack": 0.02,
	"public_endpoint": 0.10,
}

func (s *Server) quotas(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select resource_type,quota_limit from quotas where project_id=$1 and environment_id=$2 and region=$3 order by resource_type`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list quotas", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var rt string
		var lim int
		_ = rows.Scan(&rt, &lim)
		items = append(items, map[string]any{"resourceType": rt, "limit": lim, "used": s.currentUsage(r.Context(), a, rt)})
	}
	list(w, r, items, len(items))
}

func (s *Server) updateQuota(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		ResourceType string `json:"resourceType"`
		Limit        int    `json:"limit"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.ResourceType == "" || body.Limit < 0 {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "resourceType and non-negative limit are required", nil)
		return
	}
	_, err := s.db.ExecContext(r.Context(), `insert into quotas (id,account_id,project_id,environment_id,region,resource_type,quota_limit) values ($1,$2,$3,$4,$5,$6,$7) on conflict (project_id,environment_id,region,resource_type) do update set quota_limit=excluded.quota_limit, updated_at=now()`,
		newID("quota"), a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, body.ResourceType, body.Limit)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to update quota", nil)
		return
	}
	_ = s.audit(r.Context(), a, "quota:UpdateQuota", "quota", "quota", body.ResourceType, "SUCCESS", "", r.RemoteAddr, requestID(r), nil)
	success(w, r, map[string]any{"resourceType": body.ResourceType, "limit": body.Limit})
}

func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	var items []map[string]any
	for rt := range monthlyPrices {
		items = append(items, map[string]any{"resourceType": rt, "used": s.currentUsage(r.Context(), a, rt)})
	}
	sort.Slice(items, func(i, j int) bool {
		return fmt.Sprint(items[i]["resourceType"]) < fmt.Sprint(items[j]["resourceType"])
	})
	list(w, r, items, len(items))
}

func (s *Server) costs(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	total := 0.0
	var items []map[string]any
	for rt, price := range monthlyPrices {
		used := s.currentUsage(r.Context(), a, rt)
		cost := float64(used) * price
		total += cost
		items = append(items, map[string]any{"resourceType": rt, "unitMonthlyCost": price, "quantity": used, "estimatedMonthlyCost": cost})
	}
	instanceCosts, instanceTotal := s.instanceCostItems(r.Context(), a)
	items = append(items, instanceCosts...)
	total += instanceTotal
	sort.Slice(items, func(i, j int) bool {
		return fmt.Sprint(items[i]["resourceType"]) < fmt.Sprint(items[j]["resourceType"])
	})
	success(w, r, map[string]any{"currency": "LOCAL_FAKE_USD", "deterministic": true, "estimatedMonthlyCost": total, "items": items})
}

func (s *Server) auditEvents(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	result := r.URL.Query().Get("result")
	args := []any{a.AccountID}
	where := "where account_id=$1"
	if result != "" {
		args = append(args, result)
		where += fmt.Sprintf(" and result=$%d", len(args))
	}
	rows, err := s.db.QueryContext(r.Context(), `select id,actor_id,action,service,resource_type,resource_id,result,reason,source_ip,request_id,created_at from audit_events `+where+` order by created_at desc limit 200`, args...)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list audit events", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, action, service, rt, rid, res, reason, source, req string
		var actor sql.NullString
		var created time.Time
		_ = rows.Scan(&id, &actor, &action, &service, &rt, &rid, &res, &reason, &source, &req, &created)
		items = append(items, map[string]any{"id": id, "actorId": stringOrNil(actor), "action": action, "service": service, "resourceType": rt, "resourceId": rid, "result": res, "reason": reason, "sourceIp": source, "requestId": req, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) resourceExplorer(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	serviceFilter := r.URL.Query().Get("service")
	statusFilter := r.URL.Query().Get("status")
	tagFilter := strings.TrimSpace(r.URL.Query().Get("tag"))
	type source struct {
		table, typ, nameCol, statusCol, urlPrefix, service string
		hasTags                                            bool
	}
	sources := []source{
		{"users", "user", "username", "status", "/iam/users/", "iam", false},
		{"groups", "group", "name", "status", "/iam/groups/", "iam", false},
		{"policies", "policy", "name", "status", "/iam/policies/", "iam", false},
		{"access_keys", "access_key", "id", "status", "/iam/access-keys/", "iam", false},
		{"vpcs", "vpc", "name", "status", "/vpc/vpcs/", "vpc", true},
		{"subnets", "subnet", "name", "status", "/vpc/subnets/", "vpc", true},
		{"route_tables", "route_table", "name", "status", "/vpc/route-tables/", "vpc", true},
		{"routes", "route", "destination_cidr", "status", "/vpc/routes/", "vpc", true},
		{"route_table_associations", "route_table_association", "id", "status", "/vpc/associations/", "vpc", true},
		{"internet_gateways", "internet_gateway", "name", "status", "/vpc/internet-gateways/", "vpc", true},
		{"security_groups", "security_group", "name", "status", "/vpc/security-groups/", "vpc", true},
		{"iac_stacks", "iac_stack", "name", "status", "/iac/stacks/", "iac", true},
		{"instances", "instance", "name", "status", "/compute/instances/", "compute", true},
		{"instance_public_endpoints", "instance_public_endpoint", "url", "status", "/compute/endpoints/", "compute", false},
	}
	var items []map[string]any
	for _, src := range sources {
		if serviceFilter != "" && src.service != serviceFilter {
			continue
		}
		if tagFilter != "" && !src.hasTags {
			continue
		}
		scope := "account_id=$1"
		args := []any{a.AccountID}
		if src.table != "users" && src.table != "groups" && src.table != "policies" && src.table != "access_keys" {
			scope = "project_id=$1 and environment_id=$2 and region=$3"
			args = []any{a.ProjectID, a.EnvironmentID, a.Region}
		}
		tagExpr := `'{}'::jsonb::text`
		if src.hasTags {
			tagExpr = `tags::text`
		}
		q := fmt.Sprintf(`select id,%s,%s,created_at,%s from %s where %s and deleted_at is null`, src.nameCol, src.statusCol, tagExpr, src.table, scope)
		if statusFilter != "" {
			args = append(args, statusFilter)
			q += fmt.Sprintf(" and %s=$%d", src.statusCol, len(args))
		}
		if tagFilter != "" {
			if key, value, ok := strings.Cut(tagFilter, "="); ok {
				args = append(args, strings.TrimSpace(key), strings.TrimSpace(value))
				q += fmt.Sprintf(" and tags ->> $%d = $%d", len(args)-1, len(args))
			} else {
				args = append(args, tagFilter)
				q += fmt.Sprintf(" and tags ? $%d", len(args))
			}
		}
		rows, err := s.db.QueryContext(r.Context(), q, args...)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id, name, status string
			var created time.Time
			var rawTags string
			_ = rows.Scan(&id, &name, &status, &created, &rawTags)
			var tags map[string]string
			if err := json.Unmarshal([]byte(rawTags), &tags); err != nil {
				tags = map[string]string{}
			}
			items = append(items, map[string]any{"id": id, "type": src.typ, "service": src.service, "name": name, "status": status, "accountId": a.AccountID, "projectId": a.ProjectID, "environmentId": a.EnvironmentID, "region": a.Region, "createdAt": created, "tags": tags, "detailUrl": src.urlPrefix + id})
		}
		_ = rows.Close()
	}
	list(w, r, items, len(items))
}

type stackTemplate struct {
	Resources []stackResource `yaml:"resources" json:"resources"`
}

type stackResource struct {
	Type                string          `yaml:"type" json:"type"`
	Name                string          `yaml:"name" json:"name"`
	CIDR                string          `yaml:"cidr" json:"cidr"`
	VPC                 string          `yaml:"vpc" json:"vpc"`
	Public              *bool           `yaml:"public" json:"public"`
	RouteTable          string          `yaml:"routeTable" json:"routeTable"`
	Destination         string          `yaml:"destination" json:"destination"`
	TargetType          string          `yaml:"targetType" json:"targetType"`
	Target              string          `yaml:"target" json:"target"`
	Subnet              string          `yaml:"subnet" json:"subnet"`
	Inbound             []stackSGRule   `yaml:"inbound" json:"inbound"`
	Description         string          `yaml:"description" json:"description"`
	AvailabilityZone    string          `yaml:"availabilityZone" json:"availabilityZone"`
	AdditionalRawFields json.RawMessage `yaml:"-" json:"-"`
}

type stackSGRule struct {
	Protocol            string `yaml:"protocol" json:"protocol"`
	FromPort            int    `yaml:"fromPort" json:"fromPort"`
	ToPort              int    `yaml:"toPort" json:"toPort"`
	Source              string `yaml:"source" json:"source"`
	SourceSecurityGroup string `yaml:"sourceSecurityGroup" json:"sourceSecurityGroup"`
	Description         string `yaml:"description" json:"description"`
}

type stackResourceRef struct {
	LogicalName  string
	ResourceType string
	ResourceID   string
	Status       string
}

func parseStackTemplate(text string) (stackTemplate, error) {
	var t stackTemplate
	if strings.TrimSpace(text) == "" {
		return t, fmt.Errorf("template is required")
	}
	if err := yaml.Unmarshal([]byte(text), &t); err != nil {
		return t, err
	}
	if len(t.Resources) == 0 {
		return t, fmt.Errorf("resources must contain at least one item")
	}
	names := map[string]string{}
	for i, r := range t.Resources {
		if r.Type == "" || r.Name == "" {
			return t, fmt.Errorf("resource %d type and name are required", i)
		}
		if _, exists := names[r.Name]; exists {
			return t, fmt.Errorf("duplicate resource name %s", r.Name)
		}
		names[r.Name] = r.Type
		switch r.Type {
		case "vpc":
			if _, err := parsePrefix(r.CIDR); err != nil {
				return t, fmt.Errorf("vpc %s has invalid cidr", r.Name)
			}
		case "subnet":
			if r.VPC == "" || r.Public == nil {
				return t, fmt.Errorf("subnet %s requires vpc and public", r.Name)
			}
			if names[r.VPC] != "vpc" {
				return t, fmt.Errorf("subnet %s references unknown vpc %s", r.Name, r.VPC)
			}
			if _, err := parsePrefix(r.CIDR); err != nil {
				return t, fmt.Errorf("subnet %s has invalid cidr", r.Name)
			}
		case "internet_gateway":
			if r.VPC != "" && names[r.VPC] != "vpc" {
				return t, fmt.Errorf("internet_gateway %s references unknown vpc %s", r.Name, r.VPC)
			}
		case "route_table":
			if names[r.VPC] != "vpc" {
				return t, fmt.Errorf("route_table %s references unknown vpc %s", r.Name, r.VPC)
			}
		case "route":
			if names[r.RouteTable] != "route_table" {
				return t, fmt.Errorf("route %s references unknown route table %s", r.Name, r.RouteTable)
			}
			if r.TargetType == "internet_gateway" && names[r.Target] != "internet_gateway" {
				return t, fmt.Errorf("route %s references unknown internet gateway %s", r.Name, r.Target)
			}
			if _, err := parsePrefix(r.Destination); err != nil {
				return t, fmt.Errorf("route %s has invalid destination", r.Name)
			}
		case "route_table_association":
			if names[r.Subnet] != "subnet" || names[r.RouteTable] != "route_table" {
				return t, fmt.Errorf("association %s references unknown subnet or route table", r.Name)
			}
		case "security_group":
			if names[r.VPC] != "vpc" {
				return t, fmt.Errorf("security_group %s references unknown vpc %s", r.Name, r.VPC)
			}
			for _, rule := range r.Inbound {
				if rule.SourceSecurityGroup != "" && names[rule.SourceSecurityGroup] != "security_group" {
					return t, fmt.Errorf("security_group %s references unknown source sg %s", r.Name, rule.SourceSecurityGroup)
				}
			}
		default:
			return t, fmt.Errorf("resource type %s is not implemented in V1", r.Type)
		}
	}
	if err := validateStackSemantics(t); err != nil {
		return t, err
	}
	return t, nil
}

func validateStackSemantics(t stackTemplate) error {
	vpcCIDRs := map[string]netip.Prefix{}
	subnetCIDRs := map[string][]netip.Prefix{}
	subnetVPC := map[string]string{}
	routeTableVPC := map[string]string{}
	igwVPC := map[string]string{}
	sgVPC := map[string]string{}

	for _, res := range t.Resources {
		switch res.Type {
		case "vpc":
			p, err := parsePrefix(res.CIDR)
			if err != nil {
				return fmt.Errorf("vpc %s has invalid cidr", res.Name)
			}
			vpcCIDRs[res.Name] = p
		case "subnet":
			parent, ok := vpcCIDRs[res.VPC]
			if !ok {
				return fmt.Errorf("subnet %s references unknown vpc %s", res.Name, res.VPC)
			}
			p, err := parsePrefix(res.CIDR)
			if err != nil {
				return fmt.Errorf("subnet %s has invalid cidr", res.Name)
			}
			if !parent.Contains(p.Addr()) || !parent.Contains(lastAddr(p)) {
				return fmt.Errorf("subnet %s cidr must be inside vpc %s cidr", res.Name, res.VPC)
			}
			for _, sibling := range subnetCIDRs[res.VPC] {
				if overlaps(p, sibling) {
					return fmt.Errorf("subnet %s cidr overlaps another subnet in vpc %s", res.Name, res.VPC)
				}
			}
			subnetCIDRs[res.VPC] = append(subnetCIDRs[res.VPC], p)
			subnetVPC[res.Name] = res.VPC
		case "internet_gateway":
			igwVPC[res.Name] = res.VPC
		case "route_table":
			routeTableVPC[res.Name] = res.VPC
		case "route":
			if res.TargetType != "local" && res.TargetType != "internet_gateway" && res.TargetType != "nat_gateway_simulated" {
				return fmt.Errorf("route %s has invalid targetType", res.Name)
			}
			if res.TargetType == "internet_gateway" && routeTableVPC[res.RouteTable] != igwVPC[res.Target] {
				return fmt.Errorf("route %s internet gateway target must be attached to the same vpc as route table", res.Name)
			}
		case "route_table_association":
			if subnetVPC[res.Subnet] != routeTableVPC[res.RouteTable] {
				return fmt.Errorf("association %s subnet and route table must be in the same vpc", res.Name)
			}
		case "security_group":
			sgVPC[res.Name] = res.VPC
			for i, rule := range res.Inbound {
				if err := validateStackSGRule(res.Name, i, rule, sgVPC, res.VPC); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateStackSGRule(sgName string, index int, rule stackSGRule, sgVPC map[string]string, currentVPC string) error {
	if rule.Protocol != "tcp" && rule.Protocol != "udp" && rule.Protocol != "icmp" && rule.Protocol != "all" {
		return fmt.Errorf("security_group %s inbound rule %d has invalid protocol", sgName, index)
	}
	if rule.Protocol == "tcp" || rule.Protocol == "udp" {
		if rule.FromPort < 0 || rule.ToPort > 65535 || rule.FromPort > rule.ToPort {
			return fmt.Errorf("security_group %s inbound rule %d has invalid port range", sgName, index)
		}
	}
	if rule.Source != "" {
		if _, err := parsePrefix(rule.Source); err != nil {
			return fmt.Errorf("security_group %s inbound rule %d source must be a valid cidr", sgName, index)
		}
	}
	if rule.Source == "" && rule.SourceSecurityGroup == "" {
		return fmt.Errorf("security_group %s inbound rule %d requires source or sourceSecurityGroup", sgName, index)
	}
	if rule.SourceSecurityGroup != "" && sgVPC[rule.SourceSecurityGroup] != currentVPC {
		return fmt.Errorf("security_group %s inbound rule %d sourceSecurityGroup must be in the same vpc", sgName, index)
	}
	return nil
}

func (s *Server) validateStack(w http.ResponseWriter, r *http.Request) {
	type req struct {
		Template string `json:"template"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	t, err := parseStackTemplate(body.Template)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid stack template", map[string]any{"reason": err.Error()})
		return
	}
	success(w, r, map[string]any{"valid": true, "resourceCount": len(t.Resources), "warnings": []string{}})
}

func (s *Server) planStack(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Name     string `json:"name"`
		Template string `json:"template"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	t, err := parseStackTemplate(body.Template)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid stack template", map[string]any{"reason": err.Error()})
		return
	}
	var changes []map[string]any
	quotaImpact := stackQuotaImpact(t)
	cost := 0.0
	for _, res := range t.Resources {
		rt := stackTypeToResourceType(res.Type)
		cost += monthlyPrices[rt]
		changes = append(changes, map[string]any{"action": "create", "type": res.Type, "name": res.Name})
		if res.Type == "security_group" {
			for i := range res.Inbound {
				cost += monthlyPrices["security_group_rule"]
				changes = append(changes, map[string]any{"action": "create", "type": "security_group_rule", "name": fmt.Sprintf("%s:inbound:%d", res.Name, i)})
			}
		}
	}
	cost += monthlyPrices["iac_stack"]
	var warnings []string
	for rt, inc := range quotaImpact {
		if inc == 0 {
			continue
		}
		used := s.currentUsage(r.Context(), a, rt)
		var limit int
		_ = s.db.QueryRowContext(r.Context(), `select quota_limit from quotas where project_id=$1 and environment_id=$2 and region=$3 and resource_type=$4`, a.ProjectID, a.EnvironmentID, a.Region, rt).Scan(&limit)
		if limit > 0 && used+inc > limit {
			warnings = append(warnings, fmt.Sprintf("%s quota would be exceeded: %d + %d > %d", rt, used, inc, limit))
		}
	}
	success(w, r, map[string]any{"changes": changes, "warnings": warnings, "quotaImpact": quotaImpact, "estimatedLocalMonthlyCost": cost})
}

func (s *Server) applyStack(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	type req struct {
		Name     string `json:"name"`
		Template string `json:"template"`
	}
	body, ok := decode[req](w, r, s)
	if !ok {
		return
	}
	if body.Name == "" {
		body.Name = "stack-" + time.Now().Format("20060102150405")
	}
	t, err := parseStackTemplate(body.Template)
	if err != nil {
		s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", "Invalid stack template", map[string]any{"reason": err.Error()})
		return
	}
	if err := s.checkQuota(r.Context(), a, "iac_stack"); err != nil {
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	if deniedAction, decision, err := s.firstDeniedStackAction(r.Context(), a.UserID, stackCreateActions(t)); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to evaluate stack resource permissions", nil)
		return
	} else if deniedAction != "" {
		_ = s.audit(r.Context(), a, deniedAction, serviceFromAction(deniedAction), "iac_stack", "", "DENIED", string(decision.Decision), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusForbidden, "ACCESS_DENIED", "User is not authorized to apply one or more stack resources", map[string]any{"action": deniedAction, "decision": decision.Decision})
		return
	}
	if err := s.checkQuotaImpact(r.Context(), a, stackQuotaImpact(t)); err != nil {
		_ = s.audit(r.Context(), a, "iac:ApplyStack", "iac", "iac_stack", "", "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusForbidden, "QUOTA_EXCEEDED", err.Error(), nil)
		return
	}
	if err := s.preflightStackDatabase(r.Context(), a, body.Name, t); err != nil {
		_ = s.audit(r.Context(), a, "iac:ApplyStack", "iac", "iac_stack", "", "FAILED", err.Error(), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	stackID := newID("stack")
	jobID, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "iac_stack", stackID, `insert into iac_stacks (id,name,account_id,project_id,environment_id,region,status,template,desired_spec,created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		stackID, body.Name, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, body.Template, mustJSON(map[string]any{"resources": t.Resources}), a.UserID)
	if err != nil {
		s.fail(w, r, http.StatusConflict, "CONFLICT", err.Error(), nil)
		return
	}
	s.reconcileJob(r.Context(), jobID)
	logical := map[string]string{}
	var jobs []string
	for _, res := range t.Resources {
		id, j, err := s.applyStackResource(r, a, stackID, res, logical)
		if err != nil {
			_ = s.stackEvent(r.Context(), stackID, res.Type, "", "create", "FAILED", err.Error())
			s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), nil)
			return
		}
		logical[res.Name] = id
		jobs = append(jobs, j)
		_ = s.dbInsertStackResource(r.Context(), stackID, res.Name, stackTypeToResourceType(res.Type), id)
		_ = s.stackEvent(r.Context(), stackID, res.Type, id, "create", "SUCCESS", "")
		if res.Type == "security_group" {
			for i, rule := range res.Inbound {
				ruleID, ruleJob, err := s.applyStackSGRule(r, a, stackID, id, res.Name, i, rule, logical)
				if err != nil {
					s.fail(w, r, http.StatusBadRequest, "VALIDATION_ERROR", err.Error(), nil)
					return
				}
				jobs = append(jobs, ruleJob)
				_ = s.dbInsertStackResource(r.Context(), stackID, fmt.Sprintf("%s:inbound:%d", res.Name, i), "security_group_rule", ruleID)
				_ = s.stackEvent(r.Context(), stackID, "security_group_rule", ruleID, "create", "SUCCESS", "")
			}
		}
	}
	success(w, r, map[string]any{"id": stackID, "name": body.Name, "status": StatusActive, "reconcileJobId": jobID, "resourceCount": len(logical), "jobIds": jobs})
}

func (s *Server) applyStackResource(r *http.Request, a *Actor, stackID string, res stackResource, logical map[string]string) (string, string, error) {
	switch res.Type {
	case "vpc":
		id := newID("vpc")
		job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "vpc", id, `insert into vpcs (id,name,account_id,project_id,environment_id,region,cidr,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'{}'::jsonb)`,
			id, res.Name, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, res.CIDR, StatusCreating, mustJSON(res), a.UserID)
		s.reconcileJob(r.Context(), job)
		return id, job, err
	case "subnet":
		id := newID("subnet")
		if res.AvailabilityZone == "" {
			res.AvailabilityZone = a.Region + "a"
		}
		job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "subnet", id, `insert into subnets (id,name,vpc_id,account_id,project_id,environment_id,region,cidr,availability_zone,public,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'{}'::jsonb)`,
			id, res.Name, logical[res.VPC], a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, res.CIDR, res.AvailabilityZone, *res.Public, StatusCreating, mustJSON(res), a.UserID)
		s.reconcileJob(r.Context(), job)
		return id, job, err
	case "internet_gateway":
		id := newID("igw")
		job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "internet_gateway", id, `insert into internet_gateways (id,name,vpc_id,account_id,project_id,environment_id,region,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'{}'::jsonb)`,
			id, res.Name, nullString(logical[res.VPC]), a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(res), a.UserID)
		s.reconcileJob(r.Context(), job)
		return id, job, err
	case "route_table":
		id := newID("rtb")
		job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "route_table", id, `insert into route_tables (id,name,vpc_id,account_id,project_id,environment_id,region,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'{}'::jsonb)`,
			id, res.Name, logical[res.VPC], a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(res), a.UserID)
		s.reconcileJob(r.Context(), job)
		return id, job, err
	case "route":
		id := newID("route")
		target := logical[res.Target]
		job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "route", id, `insert into routes (id,name,route_table_id,account_id,project_id,environment_id,region,destination_cidr,target_type,target_id,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'{}'::jsonb)`,
			id, res.Name, logical[res.RouteTable], a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, res.Destination, res.TargetType, target, StatusCreating, mustJSON(res), a.UserID)
		s.reconcileJob(r.Context(), job)
		return id, job, err
	case "route_table_association":
		id := newID("rta")
		job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "route_table_association", id, `insert into route_table_associations (id,route_table_id,subnet_id,account_id,project_id,environment_id,region,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'{}'::jsonb)`,
			id, logical[res.RouteTable], logical[res.Subnet], a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(res), a.UserID)
		_, _ = s.db.ExecContext(r.Context(), `update subnets set route_table_id=$1 where id=$2`, logical[res.RouteTable], logical[res.Subnet])
		s.reconcileJob(r.Context(), job)
		return id, job, err
	case "security_group":
		id := newID("sg")
		job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "security_group", id, `insert into security_groups (id,name,description,vpc_id,account_id,project_id,environment_id,region,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'{}'::jsonb)`,
			id, res.Name, res.Description, logical[res.VPC], a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, StatusCreating, mustJSON(res), a.UserID)
		s.reconcileJob(r.Context(), job)
		return id, job, err
	default:
		return "", "", fmt.Errorf("%s not implemented", res.Type)
	}
}

func (s *Server) applyStackSGRule(r *http.Request, a *Actor, stackID, sgID, sgName string, index int, rule stackSGRule, logical map[string]string) (string, string, error) {
	fp, tp := rule.FromPort, rule.ToPort
	id := newID("sgr")
	sourceSG := ""
	if rule.SourceSecurityGroup != "" {
		sourceSG = logical[rule.SourceSecurityGroup]
	}
	spec := map[string]any{"direction": "inbound", "protocol": rule.Protocol, "fromPort": fp, "toPort": tp, "source": rule.Source, "sourceSecurityGroup": rule.SourceSecurityGroup}
	job, err := s.insertResource(r, a, "iac:ApplyStack", "iac", "security_group_rule", id, `insert into security_group_rules (id,security_group_id,account_id,project_id,environment_id,region,direction,protocol,from_port,to_port,source_cidr,source_security_group_id,description,status,desired_spec,created_by,tags) values ($1,$2,$3,$4,$5,$6,'inbound',$7,$8,$9,$10,$11,$12,$13,$14,$15,'{}'::jsonb)`,
		id, sgID, a.AccountID, a.ProjectID, a.EnvironmentID, a.Region, rule.Protocol, fp, tp, nullString(rule.Source), nullString(sourceSG), rule.Description, StatusCreating, mustJSON(spec), a.UserID)
	s.reconcileJob(r.Context(), job)
	return id, job, err
}

func stackTypeToResourceType(t string) string {
	switch t {
	case "route_table":
		return "route_table"
	case "route_table_association":
		return "route_table_association"
	case "internet_gateway":
		return "internet_gateway"
	case "security_group":
		return "security_group"
	default:
		return t
	}
}

func stackQuotaImpact(t stackTemplate) map[string]int {
	impact := map[string]int{"iac_stack": 1}
	for _, res := range t.Resources {
		impact[stackTypeToResourceType(res.Type)]++
		if res.Type == "security_group" {
			impact["security_group_rule"] += len(res.Inbound)
		}
	}
	return impact
}

func stackCreateActions(t stackTemplate) []string {
	var actions []string
	add := func(action string) {
		for _, existing := range actions {
			if existing == action {
				return
			}
		}
		actions = append(actions, action)
	}
	for _, res := range t.Resources {
		switch res.Type {
		case "vpc":
			add("vpc:CreateVpc")
		case "subnet":
			add("vpc:CreateSubnet")
		case "route_table":
			add("vpc:CreateRouteTable")
		case "route":
			add("vpc:CreateRoute")
		case "route_table_association":
			add("vpc:AssociateRouteTable")
		case "internet_gateway":
			add("vpc:CreateInternetGateway")
			if res.VPC != "" {
				add("vpc:AttachInternetGateway")
			}
		case "security_group":
			add("vpc:CreateSecurityGroup")
			if len(res.Inbound) > 0 {
				add("vpc:AuthorizeSecurityGroupRule")
			}
		}
	}
	return actions
}

func stackDestroyActions(resources []stackResourceRef) []string {
	var actions []string
	add := func(action string) {
		for _, existing := range actions {
			if existing == action {
				return
			}
		}
		actions = append(actions, action)
	}
	for _, res := range resources {
		switch res.ResourceType {
		case "vpc":
			add("vpc:DeleteVpc")
		case "subnet":
			add("vpc:DeleteSubnet")
		case "route_table":
			add("vpc:DeleteRouteTable")
		case "route":
			add("vpc:DeleteRoute")
		case "route_table_association":
			add("vpc:DisassociateRouteTable")
		case "internet_gateway":
			add("vpc:DetachInternetGateway")
			add("vpc:DeleteInternetGateway")
		case "security_group":
			add("vpc:DeleteSecurityGroup")
		case "security_group_rule":
			add("vpc:RevokeSecurityGroupRule")
		}
	}
	return actions
}

func (s *Server) firstDeniedStackAction(ctx context.Context, userID string, actions []string) (string, iam.Result, error) {
	for _, action := range actions {
		result, err := s.evaluate(ctx, userID, action, "*")
		if err != nil {
			return "", iam.Result{}, err
		}
		if result.Decision != iam.Allow {
			return action, result, nil
		}
	}
	return "", iam.Result{}, nil
}

func (s *Server) checkQuotaImpact(ctx context.Context, a *Actor, impact map[string]int) error {
	for resourceType, inc := range impact {
		if inc <= 0 {
			continue
		}
		var limit int
		err := s.db.QueryRowContext(ctx, `select quota_limit from quotas where project_id=$1 and environment_id=$2 and region=$3 and resource_type=$4`, a.ProjectID, a.EnvironmentID, a.Region, resourceType).Scan(&limit)
		if err != nil {
			continue
		}
		used := s.currentUsage(ctx, a, resourceType)
		if used+inc > limit {
			return fmt.Errorf("quota %s exceeded: %d + %d > %d", resourceType, used, inc, limit)
		}
	}
	return nil
}

func (s *Server) preflightStackDatabase(ctx context.Context, a *Actor, stackName string, t stackTemplate) error {
	if s.existsAny(ctx, `select 1 from iac_stacks where name=$1 and project_id=$2 and environment_id=$3 and region=$4 and deleted_at is null and status <> 'DELETED'`, stackName, a.ProjectID, a.EnvironmentID, a.Region) {
		return fmt.Errorf("stack name %s already exists in this project/environment/region", stackName)
	}
	for _, res := range t.Resources {
		switch res.Type {
		case "vpc":
			if s.existsAny(ctx, `select 1 from vpcs where name=$1 and project_id=$2 and environment_id=$3 and region=$4 and deleted_at is null and status <> 'DELETED'`, res.Name, a.ProjectID, a.EnvironmentID, a.Region) {
				return fmt.Errorf("vpc name %s already exists in this project/environment/region", res.Name)
			}
			overlap, err := s.cidrOverlaps(ctx, res.CIDR, `select cidr from vpcs where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null and status <> 'DELETED'`, a.ProjectID, a.EnvironmentID, a.Region)
			if err != nil {
				return err
			}
			if overlap {
				return fmt.Errorf("vpc %s cidr overlaps an existing vpc", res.Name)
			}
		case "internet_gateway":
			if s.existsAny(ctx, `select 1 from internet_gateways where name=$1 and project_id=$2 and environment_id=$3 and region=$4 and deleted_at is null and status <> 'DELETED'`, res.Name, a.ProjectID, a.EnvironmentID, a.Region) {
				return fmt.Errorf("internet gateway name %s already exists in this project/environment/region", res.Name)
			}
		}
	}
	return nil
}

func (s *Server) dbInsertStackResource(ctx context.Context, stackID, logicalName, rt, rid string) error {
	_, err := s.db.ExecContext(ctx, `insert into iac_stack_resources (id,stack_id,logical_name,resource_type,resource_id,status) values ($1,$2,$3,$4,$5,'ACTIVE') on conflict (stack_id,logical_name) do update set resource_id=excluded.resource_id,status=excluded.status`, newID("stackres"), stackID, logicalName, rt, rid)
	return err
}

func (s *Server) stackEvent(ctx context.Context, stackID, rt, rid, action, status, msg string) error {
	_, err := s.db.ExecContext(ctx, `insert into iac_stack_events (id,stack_id,resource_type,resource_id,action,status,message) values ($1,$2,$3,$4,$5,$6,$7)`, newID("stackevt"), stackID, rt, rid, action, status, msg)
	return err
}

func (s *Server) listStacks(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	rows, err := s.db.QueryContext(r.Context(), `select id,name,status,created_at,updated_at from iac_stacks where project_id=$1 and environment_id=$2 and region=$3 and deleted_at is null order by created_at desc`, a.ProjectID, a.EnvironmentID, a.Region)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list stacks", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, status string
		var created, updated time.Time
		_ = rows.Scan(&id, &name, &status, &created, &updated)
		items = append(items, map[string]any{"id": id, "name": name, "status": status, "createdAt": created, "updatedAt": updated})
	}
	list(w, r, items, len(items))
}

func (s *Server) getStack(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	id := chi.URLParam(r, "id")
	var name, status, template string
	var created, updated time.Time
	if err := s.db.QueryRowContext(r.Context(), `select name,status,template,created_at,updated_at from iac_stacks where id=$1 and project_id=$2 and deleted_at is null`, id, a.ProjectID).Scan(&name, &status, &template, &created, &updated); err != nil {
		s.fail(w, r, http.StatusNotFound, "NOT_FOUND", "Stack not found", nil)
		return
	}
	success(w, r, map[string]any{"id": id, "name": name, "status": status, "template": template, "createdAt": created, "updatedAt": updated})
}

func (s *Server) listStackResources(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rows, err := s.db.QueryContext(r.Context(), `select id,logical_name,resource_type,resource_id,status,created_at from iac_stack_resources where stack_id=$1 order by created_at`, id)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list stack resources", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, logical, rt, rid, status string
		var created time.Time
		_ = rows.Scan(&id, &logical, &rt, &rid, &status, &created)
		items = append(items, map[string]any{"id": id, "logicalName": logical, "resourceType": rt, "resourceId": rid, "status": status, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) listStackEvents(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rows, err := s.db.QueryContext(r.Context(), `select id,resource_type,resource_id,action,status,message,created_at from iac_stack_events where stack_id=$1 order by created_at desc`, id)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to list stack events", nil)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, rt, rid, action, status, msg string
		var created time.Time
		_ = rows.Scan(&id, &rt, &rid, &action, &status, &msg, &created)
		items = append(items, map[string]any{"id": id, "resourceType": rt, "resourceId": rid, "action": action, "status": status, "message": msg, "createdAt": created})
	}
	list(w, r, items, len(items))
}

func (s *Server) destroyStack(w http.ResponseWriter, r *http.Request) {
	a := actorFrom(r)
	stackID := chi.URLParam(r, "id")
	rows, err := s.db.QueryContext(r.Context(), `select logical_name,resource_type,resource_id,status from iac_stack_resources where stack_id=$1 order by created_at desc`, stackID)
	if err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to read stack resources", nil)
		return
	}
	defer rows.Close()
	var resources []stackResourceRef
	for rows.Next() {
		var x stackResourceRef
		_ = rows.Scan(&x.LogicalName, &x.ResourceType, &x.ResourceID, &x.Status)
		resources = append(resources, x)
	}
	order := map[string]int{"security_group_rule": 1, "route_table_association": 2, "route": 3, "internet_gateway": 4, "subnet": 5, "route_table": 6, "security_group": 7, "vpc": 8}
	sort.SliceStable(resources, func(i, j int) bool { return order[resources[i].ResourceType] < order[resources[j].ResourceType] })
	if deniedAction, decision, err := s.firstDeniedStackAction(r.Context(), a.UserID, stackDestroyActions(resources)); err != nil {
		s.fail(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to evaluate stack destroy permissions", nil)
		return
	} else if deniedAction != "" {
		_ = s.audit(r.Context(), a, deniedAction, serviceFromAction(deniedAction), "iac_stack", stackID, "DENIED", string(decision.Decision), r.RemoteAddr, requestID(r), nil)
		s.fail(w, r, http.StatusForbidden, "ACCESS_DENIED", "User is not authorized to destroy one or more stack resources", map[string]any{"action": deniedAction, "decision": decision.Decision})
		return
	}
	var destroyed []string
	for _, res := range resources {
		table := map[string]string{"vpc": "vpcs", "subnet": "subnets", "route_table": "route_tables", "route": "routes", "route_table_association": "route_table_associations", "internet_gateway": "internet_gateways", "security_group": "security_groups", "security_group_rule": "security_group_rules"}[res.ResourceType]
		if table == "" {
			continue
		}
		if res.ResourceType == "internet_gateway" {
			_, _ = s.db.ExecContext(r.Context(), `update internet_gateways set vpc_id=null where id=$1`, res.ResourceID)
		}
		jobID, err := s.markDeleting(r, a, "iac:DestroyStack", "iac", res.ResourceType, table, res.ResourceID)
		if err == nil {
			s.reconcileJob(r.Context(), jobID)
			destroyed = append(destroyed, res.ResourceID)
			_ = s.stackEvent(r.Context(), stackID, res.ResourceType, res.ResourceID, "destroy", "SUCCESS", "")
			_, _ = s.db.ExecContext(r.Context(), `update iac_stack_resources set status='DELETED' where stack_id=$1 and resource_id=$2`, stackID, res.ResourceID)
		} else {
			_ = s.stackEvent(r.Context(), stackID, res.ResourceType, res.ResourceID, "destroy", "NOOP", err.Error())
		}
	}
	jobID, err := s.markDeleting(r, a, "iac:DestroyStack", "iac", "iac_stack", "iac_stacks", stackID)
	if err == nil {
		s.reconcileJob(r.Context(), jobID)
	}
	_ = s.audit(r.Context(), a, "iac:DestroyStack", "iac", "iac_stack", stackID, "SUCCESS", "", r.RemoteAddr, requestID(r), map[string]any{"destroyed": destroyed})
	success(w, r, map[string]any{"id": stackID, "destroyedResources": destroyed, "status": StatusDeleted})
}
