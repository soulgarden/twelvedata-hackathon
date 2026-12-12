# Run locally with Docker

[Guide](../README.md) · [Previous: Verification](verification.md)

From the repository root, run these commands with Docker Compose v2 and Make.

```sh
make image
docker compose -p alerts up -d --wait postgres
docker run --rm --network alerts_default -p 127.0.0.1:18080:8080 \
  -e 'DATABASE_URL=postgres://engine:engine@postgres:5432/engine?sslmode=disable' \
  twelvedata-hackathon:local
```

The API listens at `http://127.0.0.1:18080`. Stop it with Ctrl+C, then run
`docker compose -p alerts down` to stop PostgreSQL and keep the data.
