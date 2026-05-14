# Networking

V1 implements logical networking resources in PostgreSQL:

- VPC with non-overlapping CIDR per project/environment/region.
- Subnet with CIDR inside a VPC and no overlap with sibling subnets.
- Public intent and `public_ready`.
- Route table and routes.
- Route table association, one active association per subnet.
- Internet gateway simulation, attached to at most one VPC.
- Security groups and rules, including same-VPC SG references.

`public=true` means intended public subnet. `public_ready=true` only when the subnet has a route table association and the associated route table has `0.0.0.0/0` to an attached internet gateway in the same VPC.

V1 does not configure host networking, AWS, Kubernetes NetworkPolicy, iptables, or Docker networking.

Phase 3A Compute uses VPC/subnet/security group as honest LocalCloud control-plane metadata for Docker-backed instances. LocalCloud assigns a logical private IP from the selected subnet, skipping the network address, broadcast address, simulated gateway, and simulated DNS/future IP. This IP is not assigned to the Docker container network interface.

Local public endpoints publish Docker ports on `127.0.0.1:<host_port>` by default. They require subnet `public_ready=true` and an inbound security group rule allowing the selected TCP container port from `0.0.0.0/0`. Private subnets and subnets with only `public=true` but `public_ready=false` cannot expose local public endpoints.

Delete operations enforce dependencies: VPCs cannot be deleted with child resources, subnets cannot be deleted with associations, route tables cannot be deleted while associated, IGWs cannot detach while routes target them, and SGs cannot be deleted while referenced.
