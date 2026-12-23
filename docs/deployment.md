# Synology DS418 deployment

This guide covers the first, manually managed deployment using Docker Compose in Synology Container Manager. The frontend is reachable from the LAN; the backend and PostgreSQL are not published as NAS ports. The app has no user authentication, so anyone with LAN access can use it.

## Current manual-deployment phase

GitHub Actions builds the ARM64 application images after the repository checks pass. For both pull requests and pushes to `main`, CI attaches a downloadable `lemmyscheduler-images-<commit-sha>` artifact to the workflow run. To test a proposed change before merging, download the artifact from that PR's successful CI run and deploy it manually. The NAS does not build images or need repository source.

The follow-up [handoff 12](../.handoffs/12-automated-nas-deployment.md) will publish CI-built images to a container registry and automate NAS-side retrieval/deployment. Until then, importing the CI artifact and updating the Compose project are manual.

## Prerequisites

- Synology Container Manager installed on the DS418 using the unofficial [Container Manager for all armv8](https://github.com/007revad/ContainerManager_for_all_armv8) package.
- A Container Manager project directory on a persistent NAS volume.
- A successful GitHub Actions run for the PR or `main` revision you want to deploy, with access to download its image artifact.
- Router and NAS firewall access sufficient to allow the frontend port from trusted LAN clients, with no WAN port forwarding to the NAS.
- Outbound internet access from the NAS to Lemmy for publishing.

The Compose stack targets `linux/arm64`. CI's artifact contains the backend, frontend, and PostgreSQL 17 ARM64 images, already tagged to match `compose.yaml`. No local image build is needed.

## Configure and start on the NAS

1. From the successful PR or `main` workflow run for the revision you want to deploy, download that run's `lemmyscheduler-images-<commit-sha>` artifact. It contains `lemmyscheduler-images.tar.gz`.
2. Create a project directory on a persistent NAS volume. Copy only `compose.yaml` and a newly created `.env` into it; do not copy the repository or Dockerfile.
3. In `.env`, set `POSTGRES_PASSWORD` to a new hexadecimal secret, for example generated with `openssl rand -hex 32` on your computer. Hex avoids URL-encoding issues in the backend's database URL. Set `FRONTEND_PORT` if port 3000 is already in use. Keep this file private and outside source control.
4. Import/load `lemmyscheduler-images.tar.gz` into Container Manager. If importing through the GUI is unavailable, transfer the archive and load it with Docker on the NAS.
5. Create and start a Container Manager Project from the copied `compose.yaml`. The project runs prebuilt images; it does not build from source.

When shell access is enabled on the NAS, the equivalent commands from the project directory are:

```sh
docker compose --env-file .env config --quiet
docker compose --env-file .env up -d
docker compose ps
```

The frontend is available at `http://<NAS-LAN-address>:<FRONTEND_PORT>` (port 3000 by default). Wait for PostgreSQL, backend, and frontend health checks to pass before using the app. The backend applies pending migrations at startup; a migration failure leaves it unhealthy and stops the application from serving.

The default Compose bridge network permits the backend's required outbound connection to Lemmy. Only the frontend port is published on the NAS. Restrict that port to the trusted LAN in the NAS firewall, do not set up router port forwarding, and do not expose the app through a public reverse proxy or other internet-facing service. Compose configuration alone cannot prevent a router or firewall from forwarding the published frontend port.

## Updating and operating

- Use Container Manager to stop and start the project. To update application code, download the artifact from the successful PR or `main` CI run for the desired revision, import it, then recreate the frontend and backend services. Keep the same Compose project and named database volume.
- Only the Compose file and `.env` need to remain on the NAS; the repository and build tools stay in CI or on the development machine.
- The Compose stack uses PostgreSQL 17 and a persistent volume named `lemmyscheduler-postgres-data`. Ordinary project rebuilds and restarts preserve data. Never remove this volume to update or recreate containers; do not use `docker compose down --volumes`.
- The backend is given 90 seconds to shut down gracefully so an in-flight publish can finish. Avoid updates when a post is due. If power loss or a forced stop interrupts publishing, startup recovery marks the post `needs_review`; it is never automatically retried.
- The backend applies migrations on startup. Migrations are not automatically rolled back, so reverting an application image does not necessarily restore compatibility with the current database schema. PostgreSQL major-version changes require a separate, deliberate data upgrade.
- There are no automated database backups in this deployment.

If a service does not become healthy, inspect its logs in Container Manager. Check the `.env` settings, available storage, and whether the PostgreSQL volume is mounted. Do not delete the volume as a troubleshooting shortcut.

## Security boundary

This is a single-user, trusted-LAN deployment without user authentication. Any device that can reach the frontend can manage scheduled posts and the stored Lemmy account. The Lemmy password is stored in PostgreSQL; keep NAS and LAN access appropriately restricted. CORS is not authentication.

The deployment does not expose PostgreSQL or the backend on host ports. Do not add host port mappings for either service. The frontend proxy uses `BACKEND_URL` inside the Compose network, so the browser does not need a backend address or a build-time API URL.
