#!/usr/bin/env bash
# Renders the engine configuration of a deployed stack (prod-readiness
# design D3). Runs on the host from deploy.sh, before the engine starts:
#
#   render-engine-conf.sh --templates conf.prod --secrets secrets \
#     --out engine-conf --env-file .env --env-file host.env
#
# 1. Creates each missing secret in --secrets (dir 0700, files 0600,
#    32 random bytes, URL-safe base64). Existing secrets are kept.
#    With --no-generate (a stack on OpenBao, task 2.5: --secrets is the
#    deploy's Agent output on tmpfs) a missing secret is refused instead,
#    so a value that is not in KV can never be invented here.
# 2. Renders every <name>.conf.tmpl into <name>.conf, substituting ONLY the
#    named variables below written as ${NAME}; any other `$` syntax is left
#    alone. Non-secret values come from the --env-file files (later files
#    win); secrets come only from --secrets, never from an env file.
# 3. Refuses, naming the file and leaving --out untouched, if any rendered
#    file still contains `devpassword` or `${`. Otherwise installs the files
#    in --out (0750; files 0640, written in place so single-file bind mounts
#    see the new content).
set -euo pipefail

# Named variables: non-secret (from env files, validated) and secret (from
# files in the secrets directory, lower-case names). APP_DB_PASSWORD and
# WORKER_DB_PASSWORD appear in no template: they are generated here with
# the rest, for set-db-roles.sh and render-app-env.sh (task 1.3).
NONSECRET_VARS=(PUBLIC_IP SIP_PORT RTP_START RTP_END VOIP_SUBNET POSTGRES_USER)
SECRET_VARS=(ARI_PASSWORD AMI_PASSWORD ENGINE_DB_PASSWORD POSTGRES_PASSWORD APP_DB_PASSWORD WORKER_DB_PASSWORD)

die() { echo "render-engine-conf: $*" >&2; exit 1; }

TEMPLATES="" SECRETS="" OUT="" GENERATE=1
ENV_FILES=()
while [ $# -gt 0 ]; do
  case "$1" in
    --templates) TEMPLATES="${2:?}"; shift 2 ;;
    --secrets) SECRETS="${2:?}"; shift 2 ;;
    --out) OUT="${2:?}"; shift 2 ;;
    --env-file) ENV_FILES+=("${2:?}"); shift 2 ;;
    --no-generate) GENERATE=0; shift ;;
    *) die "unknown argument: $1" ;;
  esac
done
[ -n "$TEMPLATES" ] && [ -n "$SECRETS" ] && [ -n "$OUT" ] \
  || die "usage: --templates DIR --secrets DIR --out DIR [--env-file FILE]... [--no-generate]"
[ -d "$TEMPLATES" ] || die "no templates directory: $TEMPLATES"
shopt -s nullglob
TPLS=("$TEMPLATES"/*.conf.tmpl)
[ "${#TPLS[@]}" -gt 0 ] || die "no *.conf.tmpl in $TEMPLATES"

# env_value <file> <name>: the last value of NAME=... in file (data only,
# never sourced); one pair of surrounding quotes is stripped.
env_value() {
  awk -v k="$2" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { printf "%s", v }' "$1" \
    | sed -e 's/^"\(.*\)"$/\1/' -e "s/^'\(.*\)'$/\1/"
}

valid() {
  local name="$1" v="$2" octet='(25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])'
  case "$name" in
    PUBLIC_IP) [[ "$v" =~ ^$octet(\.$octet){3}$ ]] ;;
    SIP_PORT | RTP_START | RTP_END) [[ "$v" =~ ^[0-9]{1,5}$ ]] && [ "$v" -ge 1 ] && [ "$v" -le 65535 ] ;;
    VOIP_SUBNET) [[ "$v" =~ ^$octet(\.$octet){3}/([0-9]|[12][0-9]|3[0-2])$ ]] ;;
    POSTGRES_USER) [[ "$v" =~ ^[a-z_][a-z0-9_]{0,62}$ ]] ;;
    *) return 1 ;;
  esac
}

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
chmod 0700 "$WORK"
VARS="$WORK/vars"
: > "$VARS"

for name in "${NONSECRET_VARS[@]}"; do
  value=""
  for f in "${ENV_FILES[@]}"; do
    [ -f "$f" ] || die "env file not found: $f"
    v="$(env_value "$f" "$name")"
    [ -z "$v" ] || value="$v"
  done
  [ -n "$value" ] || die "variable $name is not set in any env file"
  valid "$name" "$value" || die "variable $name has an invalid value"
  printf '%s=%s\n' "$name" "$value" >> "$VARS"
done
[ "$(env_value "$VARS" RTP_START)" -lt "$(env_value "$VARS" RTP_END)" ] \
  || die "RTP_START must be lower than RTP_END"

# Secrets: generate what is missing, check what exists.
umask 077
if [ "$GENERATE" -eq 0 ]; then
  [ -d "$SECRETS" ] || die "no secrets directory: $SECRETS (--no-generate)"
else
  [ -d "$SECRETS" ] || install -d -m 0700 "$SECRETS"
fi
chmod 0700 "$SECRETS"
# APP_DB_PASSWORD and WORKER_DB_PASSWORD are in no engine template: in
# legacy mode they are generated here for the privileged stage; from
# OpenBao they are not read at all (task 2.6: once the static roles own
# them, the deploy's Agent renders them empty).
[ "$GENERATE" -eq 1 ] || SECRET_VARS=(ARI_PASSWORD AMI_PASSWORD ENGINE_DB_PASSWORD POSTGRES_PASSWORD)
for name in "${SECRET_VARS[@]}"; do
  file="$SECRETS/$(printf '%s' "$name" | tr '[:upper:]' '[:lower:]')"
  if [ ! -e "$file" ] && [ "$GENERATE" -eq 0 ]; then
    die "secret $(basename "$file") missing in $SECRETS (--no-generate: it comes from OpenBao, never generated here)"
  fi
  if [ ! -e "$file" ]; then
    openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n' > "$file.new"
    mv "$file.new" "$file"
    echo "generated secret $(basename "$file")"
  fi
  chmod 0600 "$file"
  value="$(cat "$file")"
  [ "${#value}" -ge 32 ] || die "secret $(basename "$file") is shorter than 32 characters"
  [[ "$value" =~ ^[A-Za-z0-9_-]+$ ]] || die "secret $(basename "$file") has characters outside [A-Za-z0-9_-]"
  case "$value" in *devpassword*) die "secret $(basename "$file") is a development default" ;; esac
  printf '%s=%s\n' "$name" "$value" >> "$VARS"
done

# Render into the work directory, then check every file before installing any.
STAGE="$WORK/stage"
mkdir "$STAGE"
for tpl in "${TPLS[@]}"; do
  out="$STAGE/$(basename "$tpl" .tmpl)"
  awk -v varsfile="$VARS" '
    BEGIN {
      while ((getline line < varsfile) > 0) {
        i = index(line, "="); val[substr(line, 1, i - 1)] = substr(line, i + 1)
      }
      close(varsfile)
    }
    {
      s = $0; res = ""
      while (match(s, /\$\{[A-Z_][A-Z0-9_]*\}/)) {
        name = substr(s, RSTART + 2, RLENGTH - 3)
        if (name in val) res = res substr(s, 1, RSTART - 1) val[name]
        else res = res substr(s, 1, RSTART + RLENGTH - 1)
        s = substr(s, RSTART + RLENGTH)
      }
      print res s
    }' "$tpl" > "$out"
done

refused=0
for f in "$STAGE"/*; do
  if grep -q 'devpassword' "$f"; then
    echo "render-engine-conf: refused: $(basename "$f") contains devpassword" >&2; refused=1
  fi
  # shellcheck disable=SC2016 # a literal ${, not an expansion
  if grep -qF '${' "$f"; then
    echo "render-engine-conf: refused: $(basename "$f") has an unrendered \${...}: $(grep -oE '\$\{[^}]*\}?' "$f" | sort -u | tr '\n' ' ')" >&2
    refused=1
  fi
done
[ "$refused" -eq 0 ] || die "nothing installed in $OUT"

[ -d "$OUT" ] || install -d -m 0750 "$OUT"
chmod 0750 "$OUT"
for f in "$STAGE"/*; do
  dest="$OUT/$(basename "$f")"
  # In place (same inode): the compose file bind-mounts each file.
  cat "$f" > "$dest"
  chmod 0640 "$dest"
done
echo "rendered ${#TPLS[@]} files into $OUT"
