#!/bin/sh
# Installs phpship on a fresh VPS with Docker: asks for the domains, generates
# secrets, and starts the stack. Run from the repo root: sh deploy/install.sh
set -eu

cd "$(dirname "$0")/.."

if ! command -v docker >/dev/null 2>&1; then
	echo "error: docker is not installed. Install Docker first: https://docs.docker.com/engine/install/" >&2
	exit 1
fi
if ! docker compose version >/dev/null 2>&1; then
	echo "error: 'docker compose' is not available. Update Docker to a version with Compose v2." >&2
	exit 1
fi

echo "phpship installer"
echo
printf "Domain for the dashboard and API (e.g. phpship.example.com): "
read -r CONTROL_DOMAIN
printf "Parent domain for apps, with a wildcard DNS record *.APPS -> this server (e.g. apps.example.com): "
read -r APPS_DOMAIN
if [ -z "$CONTROL_DOMAIN" ] || [ -z "$APPS_DOMAIN" ]; then
	echo "error: both domains are required." >&2
	exit 1
fi

gen_secret() {
	if command -v openssl >/dev/null 2>&1; then
		openssl rand -hex 24
	else
		head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'
	fi
}

gen_key() {
	if command -v openssl >/dev/null 2>&1; then
		openssl rand -hex 32
	else
		head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'
	fi
}

ENV_FILE="deploy/.env"
if [ -f "$ENV_FILE" ]; then
	echo "note: $ENV_FILE already exists; leaving secrets untouched."
else
	cat >"$ENV_FILE" <<EOF
CONTROL_DOMAIN=$CONTROL_DOMAIN
APPS_DOMAIN=$APPS_DOMAIN
INTERNAL_TOKEN=$(gen_secret)
MASTER_KEY=$(gen_key)
MYSQL_ROOT_PASSWORD=$(gen_secret)
EOF
	chmod 600 "$ENV_FILE"
	echo "wrote $ENV_FILE (mode 600)."
fi

# Kernel-isolate app containers with gVisor (runsc) where possible.
APP_RUNTIME=""
if docker info --format '{{json .Runtimes}}' 2>/dev/null | grep -q '"runsc"'; then
	APP_RUNTIME="runsc"
	echo "note: Docker already knows the runsc runtime; apps will be gVisor-isolated."
elif [ "$(uname -s)" = "Linux" ] && command -v apt-get >/dev/null 2>&1; then
	SUDO=""
	if [ "$(id -u)" -ne 0 ]; then
		if command -v sudo >/dev/null 2>&1; then
			SUDO="sudo"
		else
			echo "note: not root and no sudo; skipping gVisor install (apps will use the default runtime)."
		fi
	fi
	if [ -z "$SUDO" ] && [ "$(id -u)" -eq 0 ] || [ -n "$SUDO" ]; then
		printf "Install gVisor (runsc) so app containers are kernel-isolated? [Y/n] "
		read -r WANT_GVISOR
		if [ -z "$WANT_GVISOR" ] || [ "$WANT_GVISOR" = "y" ] || [ "$WANT_GVISOR" = "Y" ]; then
			echo "Installing runsc (this restarts the Docker daemon)..."
			$SUDO apt-get update
			$SUDO apt-get install -y apt-transport-https ca-certificates curl gnupg
			curl -fsSL https://gvisor.dev/archive.key | $SUDO gpg --dearmor -o /usr/share/keyrings/gvisor-archive-keyring.gpg
			echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/gvisor-archive-keyring.gpg] https://storage.googleapis.com/gvisor/releases release main" | $SUDO tee /etc/apt/sources.list.d/gvisor.list > /dev/null
			$SUDO apt-get update
			$SUDO apt-get install -y runsc
			$SUDO runsc install
			if docker info --format '{{json .Runtimes}}' 2>/dev/null | grep -q '"runsc"'; then
				APP_RUNTIME="runsc"
				echo "gVisor installed; apps will be kernel-isolated."
			else
				echo "warning: runsc installed but Docker does not list it; apps will use the default runtime." >&2
			fi
		else
			echo "note: skipping gVisor; apps will use the default runtime."
		fi
	fi
else
	echo "note: gVisor install supports Linux with apt only; apps will use the default runtime."
fi
if [ -n "$APP_RUNTIME" ] && ! grep -q '^APP_RUNTIME=' "$ENV_FILE"; then
	echo "APP_RUNTIME=$APP_RUNTIME" >>"$ENV_FILE"
fi

echo
echo "Starting phpship..."
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d --build
echo
echo "Done. Open https://$CONTROL_DOMAIN and create the first (admin) user."
echo "Security note: the platform mounts /var/run/docker.sock, which gives it"
echo "root-equivalent control of this host. Run it on a dedicated server."
