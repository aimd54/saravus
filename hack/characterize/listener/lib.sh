# Copyright The saravus Authors
# SPDX-License-Identifier: AGPL-3.0-only
# shellcheck shell=bash
#
# Trino's users and its client, for the scripts that run this Trino. They
# set RUN and dc.

# prepare_users: the certificate and the passwords, into $RUN/tls.
prepare_users() {
  log "the certificate and the passwords"
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=trino -addext subjectAltName=DNS:trino \
    -keyout "$RUN/tls/key.pem" -out "$RUN/tls/ca.pem" > "$RUN/openssl.log" 2>&1 || die "openssl (see $RUN/openssl.log)"
  cat "$RUN/tls/key.pem" "$RUN/tls/ca.pem" > "$RUN/tls/trino.pem"
  python3 -I - > "$RUN/tls/password.db" <<'PY'
import hashlib, os
for user in ("alice", "bruno", "chloe", "airflow", "superset"):
    salt = os.urandom(16)
    print(f"{user}:1000:{salt.hex()}:{hashlib.pbkdf2_hmac('sha1', b'characterize', salt, 1000).hex()}")
PY
  chmod 644 "$RUN"/tls/*
}

# cli USER ARGS...: run Trino's client as USER. The user agent it sends
# names the kernel's release unless os.version is set.
cli() {
  local user="$1"
  shift
  dc exec -T -e TRINO_PASSWORD=characterize -e JAVA_TOOL_OPTIONS=-Dos.version=linux trino \
    trino --server https://trino:8443 --truststore-path /etc/trino/tls/ca.pem --user "$user" --password "$@"
}
# sql USER QUERY: a query that must succeed.
sql() { cli "$1" --execute "$2" > "$RUN/cli.log" 2>&1 || die "$2 (see $RUN/cli.log)"; }
