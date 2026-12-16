# DBRE Maestro

**English** | [繁體中文](README.md)

DBRE Maestro is a database governance workbench. It brings read-only SQL queries, DDL / DML / Redis change tickets, approvals, RBAC, sensitive-data masking, database connections, metadata, notifications and auditing into one place.

![DBRE Maestro dashboard](docs/assets/screenshots/en/01-dashboard.png)

More screens are in the [product tour](docs/explanation/product-tour.en.md). Everything shown in the screenshots is demo data.

## Run it locally

You need Docker, Docker Compose and `make`.

```bash
cp .env.example .env
```

Change the MySQL passwords in `.env`, then generate two different secrets:

```bash
# DBRE_ENCRYPTION_KEY: a base64-encoded 32-byte key
make gen-key

# JWT_SECRET: a separate high-entropy random string
openssl rand -base64 48
```

`DBRE_ENCRYPTION_KEY` encrypts database credentials and other sensitive data. Once data has been written it cannot be swapped freely; see [Configuration and environment variables](docs/reference/configuration.md) for what it protects and the limits on rotating it.

Start the whole local stack:

```bash
make dev
```

- Frontend: `http://localhost:5173`
- Backend health check: `http://localhost:8080/api/health`
- First start: open `/setup` to create the initial administrator

The full walkthrough is in the [local development tutorial](docs/tutorials/getting-started-local-dev.md).

### Local AWS profile

DB Metadata Inventory can use an AWS CLI profile from your machine. Set it in `.env`:

```dotenv
AWS_PROFILE=your-profile
```

With SSO, sign in first and then run `make dev`:

```bash
aws sso login --profile your-profile
```

Compose mounts `${HOME}/.aws` read-only into the app container. If Inventory Sync reports `InvalidClientTokenId`, or you need to check for a clash between SSO and static credentials, see [Configuration and environment variables](docs/reference/configuration.md#sso-profile-與-static-credentials-衝突).

## Development commands

| Command | What it does |
|---|---|
| `make dev` | Starts MySQL, the backend and the Vite frontend |
| `make dev-backend` | Starts only MySQL and the backend |
| `make dev-frontend` | Starts Vite on the host |
| `make db-only` | Starts only MySQL |
| `make test` | Runs the Go tests |
| `make test-frontend` | Runs the frontend tests |
| `make test-sql-review-e2e` | Submits, reviews and executes real tickets against throwaway MySQL and PostgreSQL targets |
| `make lint` | Runs the Go linter |
| `make screenshots` | Regenerates the documentation screenshots from demo data |
| `docker compose down` | Stops the local containers and keeps the data volume |

Frontend checks:

```bash
cd frontend
npm ci
npm run lint
npm test
npm run build
```

## Testnet and production

CI/CD for both testnet and production builds one application image from the multi-stage `Dockerfile` in the repository root. The Makefile is only the entry point for local development, not part of deployment.

To check the same image locally, run this from the repository root:

```bash
docker build -t dbre-maestro:local .
```

The image contains the React production assets, the Go server, the database migrations, `my2sql`, `gh-ost` and `pt-online-schema-change`. Runtime secrets are not baked into the image: the deployment environment injects them through Kubernetes, AWS Secrets Manager and IRSA. The Online DDL tools still have to be switched on in the platform settings before they are used.

Kubernetes / ArgoCD manifests live in separate GitOps repositories. This repository builds the application image; the deployment platform owns the image tag, runtime configuration, secrets, networking, migrations and rollout.

- [Building the application image](docs/how-to/build-application-image.md)
- [Deploying to AWS EKS](docs/how-to/deploy-to-aws-eks.md)

## Main features

- **Tickets**: DDL, DML, Redis, Query Access, SQL Export and Sensitive Access tickets, for MySQL and PostgreSQL. SQL is reviewed before it can be submitted, and MySQL DDL gets an execution plan that picks native DDL, gh-ost or pt-osc per statement.
- **SQL Editor**: read-only queries, Explain, formatting, cancellation and access requests.
- **Scheduled Reports**: run read-only SQL on a schedule and deliver the result through Lark.
- **DB Connections / Metadata**: data source connections, AWS inventory, and object snapshots with table sizes and fragmentation.
- **Masking / SQL Review**: sensitive-data masking and SQL review rules.
- **DBA tools**: binlog export, session management, table schema sync, data archiving and slow-query governance.
- **Users / RBAC / Settings**: user permissions, database scopes, workflow rules and platform settings.

## Documentation

The documentation is written in Traditional Chinese.

- [Documentation index](docs/README.md)
- [Product tour (screenshots)](docs/explanation/product-tour.en.md)
- [Project status](docs/PROJECT_STATUS.md)
- [Project map](docs/explanation/project-map.md)
- [Architecture overview](docs/explanation/architecture-overview.md)
- [Configuration and environment variables](docs/reference/configuration.md)
- [Security boundaries](docs/explanation/security-boundaries.md)
- [Guide for developers](docs/how-to/rd-user-guide.md)
- [Guide for DBAs and administrators](docs/how-to/dba-admin-user-guide.md)
