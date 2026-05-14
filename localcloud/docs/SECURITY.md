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

The seed admin password `admin123` is insecure and documented only for local development.
