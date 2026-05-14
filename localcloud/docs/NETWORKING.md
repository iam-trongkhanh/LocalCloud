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

Delete operations enforce dependencies: VPCs cannot be deleted with child resources, subnets cannot be deleted with associations, route tables cannot be deleted while associated, IGWs cannot detach while routes target them, and SGs cannot be deleted while referenced.
