package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

type config struct {
	Endpoint        string `json:"endpoint"`
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
}

func main() {
	root := &cobra.Command{Use: "localcloud", Short: "LocalCloud Console CLI"}
	root.AddCommand(authCmd(), iamCmd())
	root.AddCommand(vpcCmd(), subnetCmd(), routeTableCmd(), routeCmd(), igwCmd(), sgCmd(), auditCmd(), quotaCmd(), stackCmd())
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func iamCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "iam"}
	users := &cobra.Command{Use: "users"}
	users.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/iam/users", nil) }})
	groups := &cobra.Command{Use: "groups"}
	groups.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/iam/groups", nil) }})
	policies := &cobra.Command{Use: "policies"}
	policies.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/iam/policies", nil) }})
	cmd.AddCommand(users, groups, policies)
	return cmd
}

func authCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "auth"}
	var endpoint, key, secret string
	configure := &cobra.Command{
		Use: "configure",
		RunE: func(cmd *cobra.Command, args []string) error {
			if endpoint == "" || key == "" || secret == "" {
				return fmt.Errorf("endpoint, access-key-id and secret-access-key are required")
			}
			return saveConfig(config{Endpoint: strings.TrimRight(endpoint, "/"), AccessKeyID: key, SecretAccessKey: secret})
		},
	}
	configure.Flags().StringVar(&endpoint, "endpoint", "http://localhost:8080", "API endpoint")
	configure.Flags().StringVar(&key, "access-key-id", "", "access key id")
	configure.Flags().StringVar(&secret, "secret-access-key", "", "secret access key")
	cmd.AddCommand(configure)
	cmd.AddCommand(&cobra.Command{Use: "whoami", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/me", nil) }})
	return cmd
}

func vpcCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "vpc"}
	cmd.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/vpcs", nil) }})
	var name, cidr, id string
	create := &cobra.Command{Use: "create", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/vpcs", map[string]any{"name": name, "cidr": cidr})
	}}
	create.Flags().StringVar(&name, "name", "", "name")
	create.Flags().StringVar(&cidr, "cidr", "", "cidr")
	del := &cobra.Command{Use: "delete", RunE: func(cmd *cobra.Command, args []string) error { return do("DELETE", "/v1/vpcs/"+id, nil) }}
	del.Flags().StringVar(&id, "id", "", "vpc id")
	cmd.AddCommand(create, del)
	return cmd
}

func subnetCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "subnet"}
	cmd.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/subnets", nil) }})
	var name, vpc, cidr, id string
	var public bool
	create := &cobra.Command{Use: "create", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/subnets", map[string]any{"name": name, "vpcId": vpc, "cidr": cidr, "public": public})
	}}
	create.Flags().StringVar(&name, "name", "", "name")
	create.Flags().StringVar(&vpc, "vpc", "", "vpc id")
	create.Flags().StringVar(&cidr, "cidr", "", "cidr")
	create.Flags().BoolVar(&public, "public", false, "public subnet intent")
	del := &cobra.Command{Use: "delete", RunE: func(cmd *cobra.Command, args []string) error { return do("DELETE", "/v1/subnets/"+id, nil) }}
	del.Flags().StringVar(&id, "id", "", "subnet id")
	cmd.AddCommand(create, del)
	return cmd
}

func routeTableCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "route-table"}
	cmd.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/route-tables", nil) }})
	var name, vpc, id string
	create := &cobra.Command{Use: "create", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/route-tables", map[string]any{"name": name, "vpcId": vpc})
	}}
	create.Flags().StringVar(&name, "name", "", "name")
	create.Flags().StringVar(&vpc, "vpc", "", "vpc id")
	del := &cobra.Command{Use: "delete", RunE: func(cmd *cobra.Command, args []string) error { return do("DELETE", "/v1/route-tables/"+id, nil) }}
	del.Flags().StringVar(&id, "id", "", "route table id")
	cmd.AddCommand(create, del)
	return cmd
}

func routeCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "route"}
	var rt, dest, targetType, targetID, routeID string
	create := &cobra.Command{Use: "create", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/route-tables/"+rt+"/routes", map[string]any{"destinationCidr": dest, "targetType": targetType, "targetId": targetID})
	}}
	create.Flags().StringVar(&rt, "route-table", "", "route table id")
	create.Flags().StringVar(&dest, "destination", "", "destination cidr")
	create.Flags().StringVar(&targetType, "target-type", "", "target type")
	create.Flags().StringVar(&targetID, "target-id", "", "target id")
	del := &cobra.Command{Use: "delete", RunE: func(cmd *cobra.Command, args []string) error {
		return do("DELETE", "/v1/route-tables/"+rt+"/routes/"+routeID, nil)
	}}
	del.Flags().StringVar(&rt, "route-table", "", "route table id")
	del.Flags().StringVar(&routeID, "route-id", "", "route id")
	cmd.AddCommand(create, del)
	return cmd
}

func igwCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "igw"}
	cmd.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/internet-gateways", nil) }})
	var name, id, vpc string
	create := &cobra.Command{Use: "create", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/internet-gateways", map[string]any{"name": name})
	}}
	create.Flags().StringVar(&name, "name", "", "name")
	attach := &cobra.Command{Use: "attach", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/internet-gateways/"+id+"/attach", map[string]any{"vpcId": vpc})
	}}
	attach.Flags().StringVar(&id, "igw", "", "igw id")
	attach.Flags().StringVar(&vpc, "vpc", "", "vpc id")
	detach := &cobra.Command{Use: "detach", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/internet-gateways/"+id+"/detach", map[string]any{})
	}}
	detach.Flags().StringVar(&id, "igw", "", "igw id")
	del := &cobra.Command{Use: "delete", RunE: func(cmd *cobra.Command, args []string) error { return do("DELETE", "/v1/internet-gateways/"+id, nil) }}
	del.Flags().StringVar(&id, "id", "", "igw id")
	cmd.AddCommand(create, attach, detach, del)
	return cmd
}

func sgCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "sg"}
	cmd.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/security-groups", nil) }})
	var name, vpc, id string
	create := &cobra.Command{Use: "create", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/security-groups", map[string]any{"name": name, "vpcId": vpc})
	}}
	create.Flags().StringVar(&name, "name", "", "name")
	create.Flags().StringVar(&vpc, "vpc", "", "vpc id")
	del := &cobra.Command{Use: "delete", RunE: func(cmd *cobra.Command, args []string) error { return do("DELETE", "/v1/security-groups/"+id, nil) }}
	del.Flags().StringVar(&id, "id", "", "security group id")
	rule := &cobra.Command{Use: "rule"}
	var sg, dir, proto, source, ruleID string
	var from, to int
	add := &cobra.Command{Use: "add", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/security-groups/"+sg+"/rules", map[string]any{"direction": dir, "protocol": proto, "fromPort": from, "toPort": to, "sourceCidr": source})
	}}
	add.Flags().StringVar(&sg, "sg", "", "security group id")
	add.Flags().StringVar(&dir, "direction", "inbound", "direction")
	add.Flags().StringVar(&proto, "protocol", "tcp", "protocol")
	add.Flags().IntVar(&from, "from-port", 0, "from port")
	add.Flags().IntVar(&to, "to-port", 0, "to port")
	add.Flags().StringVar(&source, "source", "", "source CIDR")
	revoke := &cobra.Command{Use: "revoke", RunE: func(cmd *cobra.Command, args []string) error {
		return do("DELETE", "/v1/security-groups/"+sg+"/rules/"+ruleID, nil)
	}}
	revoke.Flags().StringVar(&sg, "sg", "", "security group id")
	revoke.Flags().StringVar(&ruleID, "rule-id", "", "rule id")
	rule.AddCommand(add, revoke)
	cmd.AddCommand(create, del, rule)
	return cmd
}

func auditCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "audit"}
	cmd.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/audit-events", nil) }})
	return cmd
}

func quotaCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "quota"}
	cmd.AddCommand(&cobra.Command{Use: "get", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/quotas", nil) }})
	return cmd
}

func stackCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "stack"}
	cmd.AddCommand(&cobra.Command{Use: "list", RunE: func(cmd *cobra.Command, args []string) error { return do("GET", "/v1/stacks", nil) }})
	var file, id string
	plan := &cobra.Command{Use: "plan", RunE: func(cmd *cobra.Command, args []string) error { return stackFile("POST", "/v1/stacks/plan", file, "") }}
	plan.Flags().StringVar(&file, "file", "", "template file")
	apply := &cobra.Command{Use: "apply", RunE: func(cmd *cobra.Command, args []string) error {
		return stackFile("POST", "/v1/stacks/apply", file, "cli-stack")
	}}
	apply.Flags().StringVar(&file, "file", "", "template file")
	destroy := &cobra.Command{Use: "destroy", RunE: func(cmd *cobra.Command, args []string) error {
		return do("POST", "/v1/stacks/"+id+"/destroy", map[string]any{})
	}}
	destroy.Flags().StringVar(&id, "id", "", "stack id")
	cmd.AddCommand(plan, apply, destroy)
	return cmd
}

func stackFile(method, path, file, name string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	body := map[string]any{"template": string(b)}
	if name != "" {
		body["name"] = name
	}
	return do(method, path, body)
}

func do(method, path string, body any) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, cfg.Endpoint+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-LC-Access-Key-Id", cfg.AccessKeyID)
	req.Header.Set("X-LC-Secret-Access-Key", cfg.SecretAccessKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		fmt.Fprintln(os.Stderr, string(out))
		return fmt.Errorf("request failed: %s", resp.Status)
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, out, "", "  ") == nil {
		fmt.Println(pretty.String())
	} else {
		fmt.Println(string(out))
	}
	return nil
}

func configPath() string {
	home := os.Getenv("LOCALCLOUD_CONFIG_HOME")
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".localcloud")
	}
	return filepath.Join(home, "config.json")
}

func saveConfig(cfg config) error {
	path := configPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(path, b, 0600); err != nil {
		return err
	}
	fmt.Println("configured localcloud CLI")
	return nil
}

func loadConfig() (config, error) {
	var cfg config
	b, err := os.ReadFile(configPath())
	if err != nil {
		return cfg, fmt.Errorf("run localcloud auth configure first: %w", err)
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Endpoint == "" || cfg.AccessKeyID == "" || cfg.SecretAccessKey == "" {
		return cfg, fmt.Errorf("CLI config is incomplete")
	}
	return cfg, nil
}
