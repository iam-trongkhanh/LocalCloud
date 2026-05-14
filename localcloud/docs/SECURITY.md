# Security

- Passwords are hashed with bcrypt.
- Access key secrets are generated once and stored only as bcrypt hashes.
- Access key list responses never include the secret.
- Disable/delete prevents access-key authentication.
- Audit logs must not store plaintext passwords, access key secrets, tokens, or secret values.
- CORS defaults to local web origins.
- Web auth uses an HttpOnly local-development session cookie.
- CLI auth uses local headers and is not AWS SigV4.
- Stack traces are not exposed to the frontend.
- Docker-backed instances are constrained to bridge networking, no privileged mode, no host network/PID/IPC, no arbitrary bind mounts, no Docker socket mount, no extra capabilities, and no device mounts.
- Docker socket access for the API container is powerful and local-development only.
- Compute environment values are redacted when keys contain `PASSWORD`, `SECRET`, `TOKEN`, `KEY`, `CREDENTIAL`, or `AUTH`.

The seed admin password `admin123` is insecure and documented only for local development.
