import React, { useMemo, useState } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { zodResolver } from "@hookform/resolvers/zod";
import "./styles.css";

const API = import.meta.env.VITE_API_BASE_URL || "http://localhost:8080";

type ApiList<T> = { items: T[]; pagination: { total: number }; requestId: string };
type ApiData<T> = { data: T; requestId: string };
type Me = { user: { id: string; username: string }; account: Ctx; project: Ctx; environment: Ctx; region: string };
type Ctx = { id: string; name: string };
type AnyRow = Record<string, any>;

async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(`${API}${path}`, {
    ...init,
    credentials: "include",
    headers: { "Content-Type": "application/json", ...(init.headers || {}) }
  });
  const text = await res.text();
  const body = text ? JSON.parse(text) : {};
  if (!res.ok) {
    const err = body?.error || { code: "INTERNAL_ERROR", message: res.statusText, requestId: res.headers.get("X-Request-Id") };
    throw new Error(`${err.code}: ${err.message}${err.requestId ? ` (${err.requestId})` : ""}`);
  }
  return body;
}

function useApiList<T = AnyRow>(key: string[], path: string) {
  return useQuery({ queryKey: key, queryFn: () => api<ApiList<T>>(path) });
}

const queryClient = new QueryClient();

function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <Shell />
    </QueryClientProvider>
  );
}

function Shell() {
  const [page, setPage] = useState("home");
  const me = useQuery({ queryKey: ["me"], queryFn: () => api<ApiData<Me>>("/v1/me"), retry: false });
  if (me.isError) return <Login onLogin={() => me.refetch()} />;
  if (me.isLoading) return <div className="center">Loading LocalCloud...</div>;
  const ctx = me.data!.data;
  return (
    <div className="app">
      <aside className="sidebar">
        <div className="brand">LocalCloud</div>
        {navItems.map((item) => (
          <button key={item.id} onClick={() => setPage(item.id)} className={page === item.id ? "active" : ""}>
            <span>{item.label}</span>
            {item.planned && <b>Planned</b>}
          </button>
        ))}
      </aside>
      <main>
        <TopBar ctx={ctx} onNavigate={setPage} />
        <div className="content">{renderPage(page, setPage)}</div>
      </main>
    </div>
  );
}

function Login({ onLogin }: { onLogin: () => void }) {
  const schema = z.object({ username: z.string().min(1), password: z.string().min(1) });
  const form = useForm<z.infer<typeof schema>>({ resolver: zodResolver(schema), defaultValues: { username: "admin", password: "admin123" } });
  const mutation = useMutation({
    mutationFn: (v: z.infer<typeof schema>) => api("/v1/auth/login", { method: "POST", body: JSON.stringify(v) }),
    onSuccess: onLogin
  });
  return (
    <div className="login">
      <form onSubmit={form.handleSubmit((v) => mutation.mutate(v))} className="panel auth">
        <h1>LocalCloud Console</h1>
        <p>Local AWS-like control plane for Cloud and DevOps practice.</p>
        <input {...form.register("username")} placeholder="Username" />
        <input {...form.register("password")} placeholder="Password" type="password" />
        <button type="submit" disabled={mutation.isPending}>{mutation.isPending ? "Signing in..." : "Sign in"}</button>
        {mutation.error && <div className="error">{mutation.error.message}</div>}
        <small>Local dev seed: admin / admin123. Insecure outside local practice.</small>
      </form>
    </div>
  );
}

function TopBar({ ctx, onNavigate }: { ctx: Me; onNavigate: (page: string) => void }) {
  const [query, setQuery] = useState("");
  const matches = navItems.filter((item) => item.label.toLowerCase().includes(query.toLowerCase()));
  const submit = (event: React.FormEvent) => {
    event.preventDefault();
    const match = matches[0];
    if (match) {
      onNavigate(match.id);
      setQuery("");
    }
  };
  return (
    <header className="topbar">
      <form className="service-search" onSubmit={submit}>
        <input className="search" value={query} onChange={(e) => setQuery(e.target.value)} list="service-search-results" placeholder="Search services and resources" />
        <datalist id="service-search-results">{matches.map((item) => <option key={item.id} value={item.label} />)}</datalist>
      </form>
      <select value={ctx.region} disabled title="Only local-1 is available in V1"><option>{ctx.region}</option></select>
      <select value={ctx.account.id} disabled title="Additional account switching is planned"><option value={ctx.account.id}>{ctx.account.name}</option></select>
      <select value={ctx.project.id} disabled title="Additional project switching is planned"><option value={ctx.project.id}>{ctx.project.name}</option></select>
      <select value={ctx.environment.id} disabled title="Additional environment switching is planned"><option value={ctx.environment.id}>{ctx.environment.name}</option></select>
      <span className="bell">No notifications</span>
      <span className="user">{ctx.user.username}</span>
    </header>
  );
}

const navItems = [
  ["home", "Console Home"], ["resources", "Resource Explorer"], ["iam", "IAM"], ["vpc", "VPC / Networking"],
  ["compute", "Compute"], ["kubernetes", "Kubernetes", true], ["loadbalancing", "Load Balancing", true],
  ["dns", "DNS", true], ["storage", "Object Storage", true], ["database", "Database", true], ["secrets", "Secrets Manager", true],
  ["monitoring", "Monitoring", true], ["logs", "Logs", true], ["alarms", "Alarms", true], ["audit", "Audit Trail"],
  ["quota", "Quota & Billing"], ["iac", "IaC Stacks"], ["providers", "Provider Capabilities"], ["devops", "DevOps", true], ["cli", "CLI"]
].map(([id, label, planned]) => ({ id: id as string, label: label as string, planned: Boolean(planned) }));

function renderPage(page: string, setPage: (p: string) => void) {
  if (page === "home") return <Home setPage={setPage} />;
  if (page === "resources") return <ResourceExplorer />;
  if (page === "iam") return <IAM />;
  if (page === "vpc") return <Networking />;
  if (page === "compute") return <Compute />;
  if (page === "audit") return <Audit />;
  if (page === "quota") return <QuotaBilling />;
  if (page === "iac") return <IaC />;
  if (page === "providers") return <Providers />;
  if (page === "cli") return <CLIPage />;
  const item = navItems.find((n) => n.id === page);
  return <Planned title={item?.label || "Planned service"} />;
}

function Page({ title, desc, children }: { title: string; desc: string; children: React.ReactNode }) {
  return (
    <>
      <div className="crumb">LocalCloud / {title}</div>
      <h1>{title}</h1>
      <p className="desc">{desc}</p>
      {children}
    </>
  );
}

function Home({ setPage }: { setPage: (p: string) => void }) {
  const resources = useApiList(["resources"], "/v1/resources");
  const cost = useQuery({ queryKey: ["costs"], queryFn: () => api<ApiData<any>>("/v1/costs") });
  const counts = useMemo(() => {
    const m: Record<string, number> = {};
    resources.data?.items.forEach((r) => { m[r.service] = (m[r.service] || 0) + 1; });
    return m;
  }, [resources.data]);
  return (
    <Page title="Console Home" desc="Operate local IAM, networking, Docker-backed compute, governance, and IaC resources through the backend control plane.">
      <div className="quick">
        <button onClick={() => setPage("vpc")}>Create VPC</button>
        <button onClick={() => setPage("iam")}>Create IAM user</button>
        <button onClick={() => setPage("vpc")}>Create security group</button>
        <button onClick={() => setPage("compute")}>Launch instance</button>
        <button onClick={() => setPage("audit")}>Open Audit Trail</button>
        <button onClick={() => setPage("iac")}>Open IaC Stacks</button>
      </div>
      <div className="cards">
        <Card title="IAM resources" value={counts.iam || 0} />
        <Card title="Networking resources" value={counts.vpc || 0} />
        <Card title="Compute resources" value={counts.compute || 0} />
        <Card title="IaC stacks" value={counts.iac || 0} />
        <Card title="Local monthly cost" value={(cost.data?.data.estimatedMonthlyCost || 0).toFixed(3)} />
      </div>
    </Page>
  );
}

function Card({ title, value }: { title: string; value: React.ReactNode }) {
  return <div className="card"><span>{title}</span><strong>{value}</strong></div>;
}

function ResourceExplorer() {
  const [filter, setFilter] = useState("");
  const q = useApiList(["resources"], "/v1/resources");
  const items = (q.data?.items || [])
    .filter((r) => !filter || JSON.stringify(r).toLowerCase().includes(filter.toLowerCase()))
    .map((r) => ({ ...r, tags: Object.keys(r.tags || {}).map((key) => `${key}=${r.tags[key]}`).join(", ") }));
  return <Page title="Resource Explorer" desc="Search only real V1 resources persisted in the LocalCloud database."><input className="filter" value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="Filter by id, type, status, tag" /><Table rows={items} cols={["type", "name", "id", "status", "region", "tags", "detailUrl"]} /></Page>;
}

function IAM() {
  const qc = useQueryClient();
  const [tab, setTab] = useState("users");
  const users = useApiList(["iam-users"], "/v1/iam/users");
  const groups = useApiList(["iam-groups"], "/v1/iam/groups");
  const policies = useApiList(["iam-policies"], "/v1/iam/policies");
  const [selectedUser, setSelectedUser] = useState("");
  return (
    <Page title="IAM" desc="Manage local users, groups, policies, group membership, access keys, and permission simulation.">
      <Tabs tabs={["users", "groups", "policies", "access keys", "simulator"]} current={tab} onChange={setTab} />
      {tab === "users" && <Panel title="Users"><CreateUser onDone={() => qc.invalidateQueries({ queryKey: ["iam-users"] })} /><Table rows={users.data?.items || []} cols={["username", "id", "groupCount", "accessKeyCount", "status", "createdAt"]} onSelect={(r) => setSelectedUser(r.id)} /></Panel>}
      {tab === "groups" && <Panel title="Groups"><CreateGroup onDone={() => qc.invalidateQueries({ queryKey: ["iam-groups"] })} /><AddUserToGroup users={users.data?.items || []} groups={groups.data?.items || []} onDone={() => qc.invalidateQueries()} /><Table rows={groups.data?.items || []} cols={["name", "id", "memberCount", "status", "createdAt"]} /></Panel>}
      {tab === "policies" && <Panel title="Policies"><CreatePolicy onDone={() => qc.invalidateQueries({ queryKey: ["iam-policies"] })} /><AttachPolicy policies={policies.data?.items || []} users={users.data?.items || []} groups={groups.data?.items || []} /><Table rows={policies.data?.items || []} cols={["name", "id", "status", "createdAt"]} /></Panel>}
      {tab === "access keys" && <AccessKeys users={users.data?.items || []} selectedUser={selectedUser || users.data?.items?.[0]?.id || ""} />}
      {tab === "simulator" && <Simulator users={users.data?.items || []} />}
    </Page>
  );
}

function CreateUser({ onDone }: { onDone: () => void }) {
  const form = useForm<{ username: string }>({ defaultValues: { username: "" } });
  const m = useMutation({ mutationFn: (v: any) => api("/v1/iam/users", { method: "POST", body: JSON.stringify(v) }), onSuccess: onDone });
  return <InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><input {...form.register("username")} placeholder="username" /><button>Create user</button></InlineForm>;
}

function CreateGroup({ onDone }: { onDone: () => void }) {
  const form = useForm<{ name: string }>({ defaultValues: { name: "" } });
  const m = useMutation({ mutationFn: (v: any) => api("/v1/iam/groups", { method: "POST", body: JSON.stringify(v) }), onSuccess: onDone });
  return <InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><input {...form.register("name")} placeholder="group name" /><button>Create group</button></InlineForm>;
}

function AddUserToGroup({ users, groups, onDone }: { users: AnyRow[]; groups: AnyRow[]; onDone: () => void }) {
  const form = useForm<{ userId: string; groupId: string }>({ defaultValues: { userId: users[0]?.id || "", groupId: groups[0]?.id || "" } });
  const m = useMutation({ mutationFn: (v: any) => api(`/v1/iam/groups/${v.groupId}/users`, { method: "POST", body: JSON.stringify({ userId: v.userId }) }), onSuccess: onDone });
  return <InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><Select form={form} name="userId" rows={users} label="username" /><Select form={form} name="groupId" rows={groups} label="name" /><button disabled={!users.length || !groups.length} title={!users.length || !groups.length ? "Create a user and group first" : ""}>Add user to group</button></InlineForm>;
}

function CreatePolicy({ onDone }: { onDone: () => void }) {
  const [doc, setDoc] = useState('{"Version":"2026-05-13","Statement":[{"Effect":"Allow","Action":["vpc:ListVpcs"],"Resource":"*"}]}');
  const form = useForm<{ name: string }>({ defaultValues: { name: "" } });
  const m = useMutation({ mutationFn: (v: any) => api("/v1/iam/policies", { method: "POST", body: JSON.stringify({ name: v.name, document: JSON.parse(doc) }) }), onSuccess: onDone });
  return <form className="stacked" onSubmit={form.handleSubmit((v) => m.mutate(v))}><input {...form.register("name")} placeholder="policy name" /><textarea value={doc} onChange={(e) => setDoc(e.target.value)} /><button>Create policy</button>{m.error && <div className="error">{m.error.message}</div>}</form>;
}

function AttachPolicy({ policies, users, groups }: { policies: AnyRow[]; users: AnyRow[]; groups: AnyRow[] }) {
  const qc = useQueryClient();
  const form = useForm<{ policyId: string; principalType: string; principalId: string }>({ defaultValues: { policyId: policies[0]?.id || "", principalType: "user", principalId: users[0]?.id || "" } });
  const pt = form.watch("principalType");
  const principals = pt === "group" ? groups : users;
  const m = useMutation({ mutationFn: (v: any) => api("/v1/iam/attach-policy", { method: "POST", body: JSON.stringify(v) }), onSuccess: () => qc.invalidateQueries() });
  return <InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><Select form={form} name="policyId" rows={policies} label="name" /><select {...form.register("principalType")}><option value="user">user</option><option value="group">group</option></select><Select form={form} name="principalId" rows={principals} label={pt === "group" ? "name" : "username"} /><button disabled={!policies.length || !principals.length} title={!policies.length || !principals.length ? "Create a policy and matching principal first" : ""}>Attach policy</button></InlineForm>;
}

function AccessKeys({ users, selectedUser }: { users: AnyRow[]; selectedUser: string }) {
  const [userId, setUserId] = useState(selectedUser);
  const [secret, setSecret] = useState("");
  const qc = useQueryClient();
  const keys = useApiList(["access-keys", userId], userId ? `/v1/iam/users/${userId}/access-keys` : "/v1/iam/users/none/access-keys");
  const create = useMutation({ mutationFn: () => api<ApiData<any>>("/v1/iam/access-keys", { method: "POST", body: JSON.stringify({ userId }) }), onSuccess: (res) => { setSecret(res.data.secretAccessKey); qc.invalidateQueries({ queryKey: ["access-keys", userId] }); } });
  const action = useMutation({ mutationFn: ({ id, op }: any) => api(`/v1/iam/access-keys/${id}${op === "disable" ? "/disable" : ""}`, { method: op === "delete" ? "DELETE" : "POST" }), onSuccess: () => qc.invalidateQueries({ queryKey: ["access-keys", userId] }) });
  return <Panel title="Access keys"><select value={userId} onChange={(e) => setUserId(e.target.value)}>{users.map((u) => <option key={u.id} value={u.id}>{u.username}</option>)}</select><button onClick={() => create.mutate()} disabled={!userId} title={!userId ? "Create or select a user first" : ""}>Create access key</button>{secret && <div className="secret">Secret shown once: <code>{secret}</code></div>}<Table rows={keys.data?.items || []} cols={["accessKeyId", "status", "createdAt", "lastUsedAt"]} actions={(row) => <><button onClick={() => action.mutate({ id: row.id, op: "disable" })}>Disable</button><button onClick={() => action.mutate({ id: row.id, op: "delete" })}>Delete</button></>} /></Panel>;
}

function Simulator({ users }: { users: AnyRow[] }) {
  const form = useForm<{ userId: string; action: string; resource: string }>({ defaultValues: { userId: users[0]?.id || "", action: "vpc:CreateVpc", resource: "*" } });
  const m = useMutation({ mutationFn: (v: any) => api<ApiData<any>>("/v1/iam/simulate", { method: "POST", body: JSON.stringify(v) }) });
  return <Panel title="Permission simulator"><InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><Select form={form} name="userId" rows={users} label="username" /><input {...form.register("action")} /><input {...form.register("resource")} /><button>Simulate</button></InlineForm>{m.data && <pre>{JSON.stringify(m.data.data, null, 2)}</pre>}</Panel>;
}

function Networking() {
  const qc = useQueryClient();
  const vpcs = useApiList(["vpcs"], "/v1/vpcs");
  const subnets = useApiList(["subnets"], "/v1/subnets");
  const rts = useApiList(["route-tables"], "/v1/route-tables");
  const igws = useApiList(["igws"], "/v1/internet-gateways");
  const sgs = useApiList(["sgs"], "/v1/security-groups");
  const topology = useQuery({ queryKey: ["topology"], queryFn: () => api<ApiData<any>>("/v1/network/topology") });
  const invalidate = () => qc.invalidateQueries();
  return (
    <Page title="VPC / Networking" desc="Logical V1 networking control plane: VPCs, subnets, route tables, IGWs, security groups, and public readiness.">
      <div className="grid2">
        <Panel title="Create VPC"><CreateVPC onDone={invalidate} /></Panel>
        <Panel title="Create subnet"><CreateSubnet vpcs={vpcs.data?.items || []} onDone={invalidate} /></Panel>
        <Panel title="Create route table"><CreateRouteTable vpcs={vpcs.data?.items || []} onDone={invalidate} /></Panel>
        <Panel title="Internet gateway"><IGWPanel vpcs={vpcs.data?.items || []} igws={igws.data?.items || []} onDone={invalidate} /></Panel>
        <Panel title="Routes and associations"><RoutePanel rts={rts.data?.items || []} subnets={subnets.data?.items || []} igws={igws.data?.items || []} onDone={invalidate} /></Panel>
        <Panel title="Security groups"><SecurityGroupPanel vpcs={vpcs.data?.items || []} sgs={sgs.data?.items || []} onDone={invalidate} /></Panel>
      </div>
      <Panel title="VPCs"><Table rows={vpcs.data?.items || []} cols={["name", "id", "cidr", "subnetCount", "routeTableCount", "status", "createdAt"]} /></Panel>
      <Panel title="Subnets"><Table rows={subnets.data?.items || []} cols={["name", "id", "vpcName", "cidr", "public", "publicReady", "routeTableId", "status"]} /></Panel>
      <Panel title="Route tables"><Table rows={rts.data?.items || []} cols={["name", "id", "vpcId", "status"]} /></Panel>
      <Panel title="Internet gateways"><Table rows={igws.data?.items || []} cols={["name", "id", "vpcId", "status"]} /></Panel>
      <Panel title="Security groups"><Table rows={sgs.data?.items || []} cols={["name", "id", "vpcId", "status"]} /></Panel>
      <Panel title="Network topology"><pre>{JSON.stringify(topology.data?.data || {}, null, 2)}</pre></Panel>
    </Page>
  );
}

function CreateVPC({ onDone }: { onDone: () => void }) {
  const form = useForm<{ name: string; cidr: string }>({ defaultValues: { name: "dev-vpc", cidr: "10.0.0.0/16" } });
  const m = useMutation({ mutationFn: (v: any) => api("/v1/vpcs", { method: "POST", body: JSON.stringify(v) }), onSuccess: onDone });
  return <InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><input {...form.register("name")} /><input {...form.register("cidr")} /><button>Create VPC</button></InlineForm>;
}

function CreateSubnet({ vpcs, onDone }: { vpcs: AnyRow[]; onDone: () => void }) {
  const form = useForm<{ name: string; vpcId: string; cidr: string; public: string }>({ defaultValues: { name: "public-a", cidr: "10.0.1.0/24", vpcId: vpcs[0]?.id || "", public: "true" } });
  const m = useMutation({ mutationFn: (v: any) => api("/v1/subnets", { method: "POST", body: JSON.stringify({ ...v, public: v.public === "true" }) }), onSuccess: onDone });
  return <InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><Select form={form} name="vpcId" rows={vpcs} label="name" /><input {...form.register("name")} /><input {...form.register("cidr")} /><select {...form.register("public")}><option value="true">intended public</option><option value="false">private</option></select><button disabled={!vpcs.length} title={!vpcs.length ? "Create a VPC first" : ""}>Create subnet</button></InlineForm>;
}

function CreateRouteTable({ vpcs, onDone }: { vpcs: AnyRow[]; onDone: () => void }) {
  const form = useForm<{ name: string; vpcId: string }>({ defaultValues: { name: "public-rt", vpcId: vpcs[0]?.id || "" } });
  const m = useMutation({ mutationFn: (v: any) => api("/v1/route-tables", { method: "POST", body: JSON.stringify(v) }), onSuccess: onDone });
  return <InlineForm onSubmit={form.handleSubmit((v) => m.mutate(v))} error={m.error?.message}><Select form={form} name="vpcId" rows={vpcs} label="name" /><input {...form.register("name")} /><button disabled={!vpcs.length} title={!vpcs.length ? "Create a VPC first" : ""}>Create route table</button></InlineForm>;
}

function IGWPanel({ vpcs, igws, onDone }: { vpcs: AnyRow[]; igws: AnyRow[]; onDone: () => void }) {
  const create = useForm<{ name: string }>({ defaultValues: { name: "dev-igw" } });
  const attach = useForm<{ igw: string; vpcId: string }>({ defaultValues: { igw: igws[0]?.id || "", vpcId: vpcs[0]?.id || "" } });
  const m1 = useMutation({ mutationFn: (v: any) => api("/v1/internet-gateways", { method: "POST", body: JSON.stringify(v) }), onSuccess: onDone });
  const m2 = useMutation({ mutationFn: (v: any) => api(`/v1/internet-gateways/${v.igw}/attach`, { method: "POST", body: JSON.stringify({ vpcId: v.vpcId }) }), onSuccess: onDone });
  return <><InlineForm onSubmit={create.handleSubmit((v) => m1.mutate(v))} error={m1.error?.message}><input {...create.register("name")} /><button>Create IGW</button></InlineForm><InlineForm onSubmit={attach.handleSubmit((v) => m2.mutate(v))} error={m2.error?.message}><Select form={attach} name="igw" rows={igws} label="name" /><Select form={attach} name="vpcId" rows={vpcs} label="name" /><button disabled={!igws.length || !vpcs.length} title={!igws.length || !vpcs.length ? "Create an internet gateway and VPC first" : ""}>Attach IGW</button></InlineForm></>;
}

function RoutePanel({ rts, subnets, igws, onDone }: { rts: AnyRow[]; subnets: AnyRow[]; igws: AnyRow[]; onDone: () => void }) {
  const route = useForm<{ routeTableId: string; destinationCidr: string; targetId: string }>({ defaultValues: { routeTableId: rts[0]?.id || "", destinationCidr: "0.0.0.0/0", targetId: igws[0]?.id || "" } });
  const assoc = useForm<{ routeTableId: string; subnetId: string }>({ defaultValues: { routeTableId: rts[0]?.id || "", subnetId: subnets[0]?.id || "" } });
  const m1 = useMutation({ mutationFn: (v: any) => api(`/v1/route-tables/${v.routeTableId}/routes`, { method: "POST", body: JSON.stringify({ destinationCidr: v.destinationCidr, targetType: "internet_gateway", targetId: v.targetId }) }), onSuccess: onDone });
  const m2 = useMutation({ mutationFn: (v: any) => api("/v1/route-table-associations", { method: "POST", body: JSON.stringify(v) }), onSuccess: onDone });
  return <><InlineForm onSubmit={route.handleSubmit((v) => m1.mutate(v))} error={m1.error?.message}><Select form={route} name="routeTableId" rows={rts} label="name" /><input {...route.register("destinationCidr")} /><Select form={route} name="targetId" rows={igws} label="name" /><button disabled={!rts.length || !igws.length} title={!rts.length || !igws.length ? "Create a route table and internet gateway first" : ""}>Add IGW route</button></InlineForm><InlineForm onSubmit={assoc.handleSubmit((v) => m2.mutate(v))} error={m2.error?.message}><Select form={assoc} name="routeTableId" rows={rts} label="name" /><Select form={assoc} name="subnetId" rows={subnets} label="name" /><button disabled={!rts.length || !subnets.length} title={!rts.length || !subnets.length ? "Create a route table and subnet first" : ""}>Associate subnet</button></InlineForm></>;
}

function SecurityGroupPanel({ vpcs, sgs, onDone }: { vpcs: AnyRow[]; sgs: AnyRow[]; onDone: () => void }) {
  const sg = useForm<{ name: string; vpcId: string }>({ defaultValues: { name: "frontend-sg", vpcId: vpcs[0]?.id || "" } });
  const rule = useForm<{ sg: string; sourceCidr: string; fromPort: number; toPort: number }>({ defaultValues: { sg: sgs[0]?.id || "", sourceCidr: "0.0.0.0/0", fromPort: 80, toPort: 80 } });
  const m1 = useMutation({ mutationFn: (v: any) => api("/v1/security-groups", { method: "POST", body: JSON.stringify(v) }), onSuccess: onDone });
  const m2 = useMutation({ mutationFn: (v: any) => api(`/v1/security-groups/${v.sg}/rules`, { method: "POST", body: JSON.stringify({ direction: "inbound", protocol: "tcp", fromPort: Number(v.fromPort), toPort: Number(v.toPort), sourceCidr: v.sourceCidr }) }), onSuccess: onDone });
  return <><InlineForm onSubmit={sg.handleSubmit((v) => m1.mutate(v))} error={m1.error?.message}><Select form={sg} name="vpcId" rows={vpcs} label="name" /><input {...sg.register("name")} /><button disabled={!vpcs.length} title={!vpcs.length ? "Create a VPC first" : ""}>Create SG</button></InlineForm><InlineForm onSubmit={rule.handleSubmit((v) => m2.mutate(v))} error={m2.error?.message}><Select form={rule} name="sg" rows={sgs} label="name" /><input {...rule.register("sourceCidr")} /><input type="number" {...rule.register("fromPort")} /><input type="number" {...rule.register("toPort")} /><button disabled={!sgs.length} title={!sgs.length ? "Create a security group first" : ""}>Add inbound rule</button></InlineForm></>;
}

function Compute() {
  const qc = useQueryClient();
  const instances = useApiList(["instances"], "/v1/instances");
  const images = useApiList(["compute-images"], "/v1/compute/images");
  const types = useApiList(["instance-types"], "/v1/compute/instance-types");
  const profiles = useApiList(["workload-profiles"], "/v1/compute/workload-profiles");
  const vpcs = useApiList(["vpcs"], "/v1/vpcs");
  const subnets = useApiList(["subnets"], "/v1/subnets");
  const sgs = useApiList(["sgs"], "/v1/security-groups");
  const quotas = useApiList(["quotas"], "/v1/quotas");
  const providers = useQuery({ queryKey: ["providers"], queryFn: () => api<ApiData<any>>("/v1/provider-capabilities") });
  const [selected, setSelected] = useState("");
  const selectedInstance = instances.data?.items.find((i) => i.id === selected) || instances.data?.items[0];
  const docker = providers.data?.data.providers?.find((p: AnyRow) => p.name === "docker");
  const dockerReady = Boolean(docker?.enabled && docker?.healthy);
  const running = instances.data?.items.filter((i) => i.status === "RUNNING").length || 0;
  const stopped = instances.data?.items.filter((i) => i.status === "STOPPED").length || 0;
  const failed = instances.data?.items.filter((i) => String(i.status).includes("FAILED")).length || 0;
  const publicEndpoints = instances.data?.items.filter((i) => i.publicEndpoint).length || 0;
  const quota = (name: string) => quotas.data?.items.find((q) => q.resourceType === name);
  const invalidate = () => qc.invalidateQueries();
  return (
    <Page title="Compute" desc="EC2-like LocalCloud instances backed by real Docker containers. VPC, subnet, and security groups remain LocalCloud control-plane resources.">
      <div className="cards">
        <Card title="Instances" value={instances.data?.pagination.total || 0} />
        <Card title="Running" value={running} />
        <Card title="Stopped" value={stopped} />
        <Card title="Failed" value={failed} />
        <Card title="Public endpoints" value={publicEndpoints} />
        <Card title="CPU quota" value={quota("compute_vcpu") ? `${quota("compute_vcpu")!.used}/${quota("compute_vcpu")!.limit}` : "0/0"} />
        <Card title="RAM quota MB" value={quota("compute_memory_mb") ? `${quota("compute_memory_mb")!.used}/${quota("compute_memory_mb")!.limit}` : "0/0"} />
        <Card title="Docker provider" value={dockerReady ? "healthy" : "unavailable"} />
      </div>
      {!dockerReady && <div className="error">Docker provider unavailable: {docker?.reason || "provider capability could not be checked"}</div>}
      <div className="grid2">
        <Panel title="Launch instance">
          <LaunchInstance images={images.data?.items || []} types={types.data?.items || []} profiles={profiles.data?.items || []} vpcs={vpcs.data?.items || []} subnets={subnets.data?.items || []} sgs={sgs.data?.items || []} disabled={!dockerReady} onDone={invalidate} />
        </Panel>
        <Panel title="Provider model">
          <p className="desc">Public endpoints are local-only by default and bind to 127.0.0.1. The LocalCloud private IP is logical metadata, not the Docker bridge IP.</p>
          <p className="desc">Runtime state comes from Docker. Application readiness is separate and is only marked ready when a real HTTP readiness check succeeds.</p>
          <button disabled title="Persistent volumes are planned for a later phase.">Attach volume</button>
        </Panel>
      </div>
      <Panel title="Instances">
        <Table rows={instances.data?.items || []} cols={["name", "id", "status", "runtimeStatus", "readinessStatus", "imageRef", "instanceType", "vpcId", "subnetId", "localcloudPrivateIp", "publicEndpoint", "vcpu", "memoryMb", "createdAt"]} onSelect={(r) => setSelected(r.id)} actions={(row) => <InstanceActions row={row} disabled={!dockerReady} onDone={invalidate} onLogs={() => setSelected(row.id)} />} />
      </Panel>
      {selectedInstance && <InstanceRuntime instance={selectedInstance} dockerReady={dockerReady} />}
    </Page>
  );
}

function LaunchInstance({ images, types, profiles, vpcs, subnets, sgs, disabled, onDone }: { images: AnyRow[]; types: AnyRow[]; profiles: AnyRow[]; vpcs: AnyRow[]; subnets: AnyRow[]; sgs: AnyRow[]; disabled: boolean; onDone: () => void }) {
  const [name, setName] = useState("web-1");
  const [imageId, setImageId] = useState("");
  const [instanceType, setInstanceType] = useState("lc.micro");
  const [vpcId, setVpcId] = useState("");
  const [subnetId, setSubnetId] = useState("");
  const [sgId, setSgId] = useState("");
  const [publicEndpoint, setPublicEndpoint] = useState(true);
  const [containerPort, setContainerPort] = useState(80);
  const [envText, setEnvText] = useState("");
  const img = images.find((i) => i.id === (imageId || images[0]?.id));
  const subnet = subnets.find((s) => s.id === (subnetId || subnets[0]?.id));
  const selectedType = instanceType || img?.recommendedInstanceType || types[0]?.id || "";
  const minType = types.find((t) => t.id === img?.minimumInstanceType);
  const launch = useMutation({
    mutationFn: () => api<ApiData<any>>("/v1/instances", {
      method: "POST",
      headers: { "Idempotency-Key": `ui-${name}-${Date.now()}` },
      body: JSON.stringify({
        name,
        imageId: imageId || images[0]?.id,
        instanceType: selectedType,
        vpcId: vpcId || vpcs[0]?.id,
        subnetId: subnetId || subnets[0]?.id,
        securityGroupIds: [sgId || sgs[0]?.id].filter(Boolean),
        publicEndpoint: { enabled: publicEndpoint, containerPort: Number(containerPort), protocol: "http" },
        env: parseEnv(envText)
      })
    }),
    onSuccess: onDone
  });
  const cannotLaunch = disabled || !images.length || !types.length || !vpcs.length || !subnets.length || !sgs.length;
  const publicBlocked = publicEndpoint && (!subnet?.public || !subnet?.publicReady);
  return (
    <div className="stacked">
      <div className="grid2 compact">
        <label>Image<select value={imageId || images[0]?.id || ""} onChange={(e) => { const next = images.find((i) => i.id === e.target.value); setImageId(e.target.value); setContainerPort(next?.defaultPort || 80); setInstanceType(next?.recommendedInstanceType || "lc.micro"); }}>{images.map((i) => <option key={i.id} value={i.id}>{i.fullRef}</option>)}</select></label>
        <label>Instance type<select value={selectedType} onChange={(e) => setInstanceType(e.target.value)}>{types.map((t) => <option key={t.id} value={t.id} disabled={minType ? !typeAtLeast(t, minType) : false}>{t.id} - {t.vcpu} CPU / {t.memoryMb} MB</option>)}</select></label>
        <label>Name<input value={name} onChange={(e) => setName(e.target.value)} /></label>
        <label>VPC<select value={vpcId || vpcs[0]?.id || ""} onChange={(e) => setVpcId(e.target.value)}>{vpcs.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}</select></label>
        <label>Subnet<select value={subnetId || subnets[0]?.id || ""} onChange={(e) => setSubnetId(e.target.value)}>{subnets.map((s) => <option key={s.id} value={s.id}>{s.name} {s.publicReady ? "(public ready)" : ""}</option>)}</select></label>
        <label>Security group<select value={sgId || sgs[0]?.id || ""} onChange={(e) => setSgId(e.target.value)}>{sgs.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</select></label>
        <label>Container port<input type="number" value={containerPort} onChange={(e) => setContainerPort(Number(e.target.value))} /></label>
      </div>
      <label className="check"><input type="checkbox" checked={publicEndpoint} disabled={!subnet?.publicReady} onChange={(e) => setPublicEndpoint(e.target.checked)} /> Local public endpoint on 127.0.0.1</label>
      <textarea value={envText} onChange={(e) => setEnvText(e.target.value)} placeholder={"Environment variables, one KEY=VALUE per line. Sensitive keys are redacted in API responses and audit logs."} />
      <div className="cards mini">
        <Card title="Minimum type" value={img?.minimumInstanceType || ""} />
        <Card title="Recommended type" value={img?.recommendedInstanceType || ""} />
        <Card title="Default port" value={img?.defaultPort || ""} />
        <Card title="Workload profiles" value={profiles.length} />
      </div>
      {img?.warning && <div className="error">{img.warning}</div>}
      {img?.requiresPersistentVolume && <div className="error">This image normally requires persistent storage. Phase 3A does not implement persistent volumes yet.</div>}
      {String(img?.tag || "").includes("latest") && <div className="error">This image uses :latest for learning only. Required smoke tests do not depend on :latest images.</div>}
      {publicBlocked && <div className="error">Public endpoint requires a subnet with public_ready=true and a security group rule allowing the selected TCP port.</div>}
      {launch.error && <div className="error">{launch.error.message}</div>}
      <button disabled={cannotLaunch || publicBlocked || launch.isPending} title={disabled ? "Docker provider is unavailable" : cannotLaunch ? "Create VPC, subnet, security group, image, and instance type metadata first" : publicBlocked ? "Public endpoint requires public_ready subnet and SG inbound rule" : ""} onClick={() => launch.mutate()}>{launch.isPending ? "Launching..." : "Launch instance"}</button>
    </div>
  );
}

function InstanceActions({ row, disabled, onDone, onLogs }: { row: AnyRow; disabled: boolean; onDone: () => void; onLogs: () => void }) {
  const action = useMutation({ mutationFn: (op: string) => api(op === "terminate" ? `/v1/instances/${row.id}` : `/v1/instances/${row.id}/${op}`, { method: op === "terminate" ? "DELETE" : "POST", body: op === "terminate" ? undefined : "{}" }), onSuccess: onDone });
  const title = disabled ? "Docker provider is unavailable" : "";
  return <div className="row-actions"><button disabled={disabled} title={title} onClick={() => action.mutate("start")}>Start</button><button disabled={disabled} title={title} onClick={() => action.mutate("stop")}>Stop</button><button disabled={disabled} title={title} onClick={() => action.mutate("restart")}>Restart</button><button disabled={disabled} title={title} onClick={() => action.mutate("sync")}>Refresh provider state</button><button disabled={disabled} title={title} onClick={() => action.mutate("terminate")}>Terminate</button><button disabled={disabled} title={title} onClick={onLogs}>Logs</button>{action.error && <span className="error">{action.error.message}</span>}</div>;
}

function InstanceRuntime({ instance, dockerReady }: { instance: AnyRow; dockerReady: boolean }) {
  const [tail, setTail] = useState(100);
  const logs = useQuery({ queryKey: ["instance-logs", instance.id, tail], queryFn: () => api<ApiData<any>>(`/v1/instances/${instance.id}/logs?tail=${tail}`), enabled: false });
  const stats = useQuery({ queryKey: ["instance-stats", instance.id], queryFn: () => api<ApiData<any>>(`/v1/instances/${instance.id}/stats`), enabled: false });
  const events = useApiList(["instance-events", instance.id], `/v1/instances/${instance.id}/events`);
  return (
    <Panel title={`Instance detail: ${instance.name || instance.id}`}>
      <div className="grid2">
        <div>
          <h2>Summary</h2>
          <Table rows={[instance]} cols={["id", "status", "runtimeStatus", "readinessStatus", "imageRef", "instanceType", "localcloudPrivateIp", "publicEndpoint"]} />
          <p className="desc">Container RUNNING does not mean the application is ready. Readiness is shown separately and may remain unknown or starting.</p>
        </div>
        <div>
          <h2>Runtime</h2>
          <pre>{JSON.stringify(instance, null, 2)}</pre>
          <button disabled={!dockerReady} title={!dockerReady ? "Docker provider is unavailable" : ""} onClick={() => stats.refetch()}>Refresh stats</button>
          {stats.error && <div className="error">{stats.error.message}</div>}
          {stats.data && <pre>{JSON.stringify(stats.data.data, null, 2)}</pre>}
        </div>
      </div>
      <Panel title="Real Docker logs">
        <InlineForm onSubmit={(e) => { e.preventDefault(); logs.refetch(); }}><input type="number" value={tail} onChange={(e) => setTail(Number(e.target.value))} /><button disabled={!dockerReady} title={!dockerReady ? "Docker provider is unavailable" : ""}>Refresh logs</button></InlineForm>
        {logs.error && <div className="error">{logs.error.message}</div>}
        {logs.data && <><pre>{logs.data.data.logs || ""}</pre>{logs.data.data.truncated && <span className="badge">truncated</span>}</>}
      </Panel>
      <Panel title="Instance events"><Table rows={events.data?.items || []} cols={["createdAt", "eventType", "message", "details"]} /></Panel>
    </Panel>
  );
}

function parseEnv(text: string) {
  const env: Record<string, string> = {};
  text.split("\n").map((line) => line.trim()).filter(Boolean).forEach((line) => {
    const [key, ...rest] = line.split("=");
    if (key) env[key] = rest.join("=");
  });
  return env;
}

function typeAtLeast(selected: AnyRow, minimum: AnyRow) {
  return Number(selected.vcpu) >= Number(minimum.vcpu) && Number(selected.memoryMb) >= Number(minimum.memoryMb);
}

function Audit() {
  const q = useApiList(["audit"], "/v1/audit-events");
  return <Page title="Audit Trail" desc="Every successful, denied, and actor-known failed operation writes a request_id scoped audit event."><Table rows={q.data?.items || []} cols={["createdAt", "actorId", "action", "resourceType", "resourceId", "result", "sourceIp", "requestId", "reason"]} /></Page>;
}

function QuotaBilling() {
  const quotas = useApiList(["quotas"], "/v1/quotas");
  const costs = useQuery({ queryKey: ["costs"], queryFn: () => api<ApiData<any>>("/v1/costs") });
  return <Page title="Quota & Billing" desc="Deterministic local cost simulation only. No real billing exists."><div className="cards">{quotas.data?.items.map((q) => <Card key={q.resourceType} title={`${q.resourceType} quota`} value={`${q.used}/${q.limit}`} />)}<Card title="Estimated monthly local cost" value={(costs.data?.data.estimatedMonthlyCost || 0).toFixed(3)} /></div><Table rows={costs.data?.data.items || []} cols={["resourceType", "quantity", "unitMonthlyCost", "estimatedMonthlyCost"]} /></Page>;
}

function IaC() {
  const qc = useQueryClient();
  const stacks = useApiList(["stacks"], "/v1/stacks");
  const [template, setTemplate] = useState(defaultTemplate);
  const [name, setName] = useState("dev-stack");
  const [result, setResult] = useState<any>(null);
  const call = useMutation({ mutationFn: ({ path }: { path: string }) => api<ApiData<any>>(path, { method: "POST", body: JSON.stringify({ name, template }) }), onSuccess: (res) => { setResult(res.data); qc.invalidateQueries(); } });
  const destroy = useMutation({ mutationFn: (id: string) => api(`/v1/stacks/${id}/destroy`, { method: "POST", body: "{}" }), onSuccess: () => qc.invalidateQueries() });
  return <Page title="IaC Stacks" desc="Validate, plan, apply, and destroy V1 networking YAML through the same API service paths."><div className="stacked"><input value={name} onChange={(e) => setName(e.target.value)} /><textarea className="template" value={template} onChange={(e) => setTemplate(e.target.value)} /><div className="quick"><button onClick={() => call.mutate({ path: "/v1/stacks/validate" })}>Validate</button><button onClick={() => call.mutate({ path: "/v1/stacks/plan" })}>Plan</button><button onClick={() => call.mutate({ path: "/v1/stacks/apply" })}>Apply</button></div>{call.error && <div className="error">{call.error.message}</div>}{result && <pre>{JSON.stringify(result, null, 2)}</pre>}</div><Panel title="Stacks"><Table rows={stacks.data?.items || []} cols={["name", "id", "status", "createdAt"]} actions={(row) => <button onClick={() => destroy.mutate(row.id)}>Destroy</button>} /></Panel></Page>;
}

function Providers() {
  const q = useQuery({ queryKey: ["providers"], queryFn: () => api<ApiData<any>>("/v1/provider-capabilities") });
  return <Page title="Provider Capabilities" desc="V1 intentionally keeps runtime providers disabled unless implemented."><Table rows={q.data?.data.providers || []} cols={["name", "enabled", "healthy", "reason", "requiredForServices"]} /></Page>;
}

function CLIPage() {
  return <Page title="CLI" desc="Access-key authenticated CLI for local cloud operations."><pre>{`localcloud auth configure --endpoint http://localhost:8080 --access-key-id <id> --secret-access-key <secret>
localcloud auth whoami
localcloud vpc create --name dev-vpc --cidr 10.0.0.0/16
localcloud subnet create --name public-a --vpc vpc-xxxx --cidr 10.0.1.0/24 --public
localcloud stack plan --file examples/vpc.yaml
localcloud stack apply --file examples/vpc.yaml`}</pre></Page>;
}

function Planned({ title }: { title: string }) {
  return <Page title={title} desc="This service is scaffolded only for Phase 3-5."><span className="badge">Planned</span><p>Future scope will add real provider integration and resource lifecycle APIs. Required providers are shown on Provider Capabilities. No runtime data is displayed here because the service is not implemented in V1.</p><button disabled title="This action requires a future implemented provider">Create resource</button></Page>;
}

function Panel({ title, children }: { title: string; children: React.ReactNode }) { return <section className="panel"><h2>{title}</h2>{children}</section>; }
function Tabs({ tabs, current, onChange }: { tabs: string[]; current: string; onChange: (v: string) => void }) { return <div className="tabs">{tabs.map((t) => <button key={t} onClick={() => onChange(t)} className={t === current ? "active" : ""}>{t}</button>)}</div>; }
function InlineForm({ onSubmit, children, error }: { onSubmit: React.FormEventHandler; children: React.ReactNode; error?: string }) { return <form className="inline" onSubmit={onSubmit}>{children}{error && <span className="error">{error}</span>}</form>; }
function Select({ form, name, rows, label }: { form: any; name: string; rows: AnyRow[]; label: string }) { return <select {...form.register(name)}>{rows.map((r) => <option key={r.id} value={r.id}>{r[label] || r.name || r.id}</option>)}</select>; }
function Table({ rows, cols, actions, onSelect }: { rows: AnyRow[]; cols: string[]; actions?: (row: AnyRow) => React.ReactNode; onSelect?: (row: AnyRow) => void }) {
  return <div className="table-wrap"><table><thead><tr>{cols.map((c) => <th key={c}>{c}</th>)}{actions && <th>Actions</th>}</tr></thead><tbody>{rows.length === 0 ? <tr><td colSpan={cols.length + (actions ? 1 : 0)} className="empty">No resources found.</td></tr> : rows.map((row) => <tr key={row.id || JSON.stringify(row)} onClick={() => onSelect?.(row)}>{cols.map((c) => <td key={c}>{format(row[c])}</td>)}{actions && <td>{actions(row)}</td>}</tr>)}</tbody></table></div>;
}
function format(v: any): React.ReactNode { if (Array.isArray(v)) return v.join(", "); if (typeof v === "boolean") return v ? "true" : "false"; if (v == null) return ""; if (typeof v === "object") return JSON.stringify(v); return String(v); }

const defaultTemplate = `resources:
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
`;

createRoot(document.getElementById("root")!).render(<App />);
