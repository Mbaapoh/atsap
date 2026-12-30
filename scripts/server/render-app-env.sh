#!/usr/bin/env bash
# Writes the app's credentials into a deployed stack's .env from the host
# secrets (prod-readiness task 1.3, design D3). Runs on the host from
# deploy.sh, after render-engine-conf.sh has created the secrets:
#
#   render-app-env.sh --secrets secrets --env-file .env
#
# Sets these keys (replacing every existing line of the key, appending a
# missing one) and leaves every other line as it is:
#   ARI_USERNAME, ARI_PASSWORD        ari.conf's [voipapp], ari_password
#   AMI_USERNAME, AMI_PASSWORD        manager.conf's [voipapp], ami_password
#   DATABASE_URL                      atsapbx_app, app_db_password
#   DATABASE_WORKER_URL               atsap_outbox_worker, worker_db_password
#   POSTGRES_PASSWORD                 the superuser, postgres_password
# The hosts and database match docker-compose.server.yml's services.
#
# Then writes app.env next to it: .env without its POSTGRES_ lines, the app
# container's only env file (task 1.7). The superuser's password stays in
# .env, which compose reads to interpolate the postgres service alone.
#
# With --openbao (a stack migrated to OpenBao, task 2.4) no secret is read
# or written: app.env drops every value the app's Agent renders (ARI/AMI
# passwords, JWT keys, SMTP credentials, the Google client secret, the
# licence token) and names the database users without a password (the app
# reads DATABASE_PASSWORD_FILE and DATABASE_WORKER_PASSWORD_FILE, and a
# URL with a password beside the file stops it). .env is left as it is,
# unless --strip-secrets: then .env loses the same lines and
# POSTGRES_PASSWORD too (deploy.sh, once /readyz is ready; D14.5 step 4).
#
#   render-app-env.sh --openbao [--strip-secrets] --env-file .env
#
# Refuses, leaving .env untouched, if the result still contains
# `devpassword`. The file is replaced atomically, mode 0600. Idempotent: a
# re-run with the same secrets leaves both files byte-identical.
set -euo pipefail

die() { echo "render-app-env: $*" >&2; exit 1; }

SECRETS="" ENV_FILE="" OPENBAO=0 STRIP=0
while [ $# -gt 0 ]; do
  case "$1" in
    --secrets) SECRETS="${2:?}"; shift 2 ;;
    --env-file) ENV_FILE="${2:?}"; shift 2 ;;
    --openbao) OPENBAO=1; shift ;;
    --strip-secrets) STRIP=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
done
if [ "$OPENBAO" -eq 1 ]; then
  [ -z "$SECRETS" ] && [ -n "$ENV_FILE" ] || die "usage: --openbao [--strip-secrets] --env-file FILE (no --secrets)"
else
  [ "$STRIP" -eq 0 ] || die "--strip-secrets needs --openbao"
  [ -n "$SECRETS" ] && [ -n "$ENV_FILE" ] || die "usage: --secrets DIR --env-file FILE"
fi
[ -f "$ENV_FILE" ] || die "env file not found: $ENV_FILE"

secret() {
  local file="$SECRETS/$1" v
  [ -f "$file" ] || die "secret $1 missing in $SECRETS (render-engine-conf.sh creates it)"
  v="$(cat "$file")"
  [ "${#v}" -ge 32 ] && [[ "$v" =~ ^[A-Za-z0-9_-]+$ ]] || die "secret $1 is malformed"
  case "$v" in *devpassword*) die "secret $1 is a development default" ;; esac
  printf '%s' "$v"
}

if [ "$OPENBAO" -eq 1 ]; then
  KEYS=(ARI_USERNAME AMI_USERNAME DATABASE_URL DATABASE_WORKER_URL)
  declare -A VAL=(
    [ARI_USERNAME]=voipapp
    [AMI_USERNAME]=voipapp
    [DATABASE_URL]="postgres://atsapbx_app@postgres:5432/atsapbx?sslmode=disable"
    [DATABASE_WORKER_URL]="postgres://atsap_outbox_worker@postgres:5432/atsapbx?sslmode=disable"
  )
  # Rendered by the app's Agent (docker-compose.openbao-agent.yml *_FILE).
  DROP="ARI_PASSWORD AMI_PASSWORD ATSAPBX_JWT_KEY ATSAPBX_JWT_PREVIOUS_KEYS ATSAPBX_MEDIA_SIGNING_KEY ATSAPBX_SMTP_USER ATSAPBX_SMTP_PASSWORD GOOGLE_OIDC_CLIENT_SECRET ATSAPBX_LICENSE_TOKEN"
  [ "$STRIP" -eq 0 ] || DROP+=" POSTGRES_PASSWORD"
else
  KEYS=(ARI_USERNAME ARI_PASSWORD AMI_USERNAME AMI_PASSWORD DATABASE_URL DATABASE_WORKER_URL POSTGRES_PASSWORD)
  # Plain assignments, so a missing or malformed secret stops the script.
  ari="$(secret ari_password)"
  ami="$(secret ami_password)"
  app="$(secret app_db_password)"
  worker="$(secret worker_db_password)"
  super="$(secret postgres_password)"
  declare -A VAL=(
    [ARI_USERNAME]=voipapp
    [ARI_PASSWORD]="$ari"
    [AMI_USERNAME]=voipapp
    [AMI_PASSWORD]="$ami"
    [DATABASE_URL]="postgres://atsapbx_app:${app}@postgres:5432/atsapbx?sslmode=disable"
    [DATABASE_WORKER_URL]="postgres://atsap_outbox_worker:${worker}@postgres:5432/atsapbx?sslmode=disable"
    [POSTGRES_PASSWORD]="$super"
  )
  DROP=""
fi

umask 077
DIR="$(dirname "$ENV_FILE")"
NEW="$(mktemp "$DIR/.env.XXXXXX")"
APP_ENV="$DIR/app.env"
APP_NEW="$(mktemp "$DIR/.app.env.XXXXXX")"
VARS="$(mktemp)"
trap 'rm -f "$NEW" "$APP_NEW" "$VARS"' EXIT
# The values go to awk through a 0600 file, never on a command line.
for k in "${KEYS[@]}"; do printf '%s=%s\n' "$k" "${VAL[$k]}" >> "$VARS"; done
awk -v varsfile="$VARS" -v drop="$DROP" '
  BEGIN {
    while ((getline line < varsfile) > 0) {
      i = index(line, "="); k = substr(line, 1, i - 1); val[k] = substr(line, i + 1); order[++n] = k
    }
    close(varsfile)
    m = split(drop, d, " "); for (i = 1; i <= m; i++) dropped[d[i]] = 1
  }
  {
    eq = index($0, "=")
    k = eq > 1 ? substr($0, 1, eq - 1) : ""
    if (k in dropped) next
    if (k in val) {
      if (!(k in done)) { print k "=" val[k]; done[k] = 1 }
      next
    }
    print
  }
  END { for (i = 1; i <= n; i++) if (!(order[i] in done)) print order[i] "=" val[order[i]] }
' "$ENV_FILE" > "$NEW"

if grep -q devpassword "$NEW"; then
  die "refused: $(basename "$ENV_FILE") would still contain devpassword (keys: $(grep devpassword "$NEW" | cut -d= -f1 | sort -u | tr '\n' ' ')); left unchanged"
fi
{ grep -v '^POSTGRES_' "$NEW" || true; } > "$APP_NEW"

# install_file <new> <dest>: replaces <dest> atomically (0600) unless equal.
install_file() {
  chmod 0600 "$1"
  if cmp -s "$1" "$2"; then
    chmod 0600 "$2"
    echo "$(basename "$2"): credentials unchanged"
  else
    mv "$1" "$2"
    echo "$(basename "$2"): credentials written from secrets"
  fi
}
if [ "$OPENBAO" -eq 1 ] && [ "$STRIP" -eq 0 ]; then
  rm -f "$NEW" # .env keeps its lines until the deploy strips them
else
  install_file "$NEW" "$ENV_FILE"
fi
install_file "$APP_NEW" "$APP_ENV"
