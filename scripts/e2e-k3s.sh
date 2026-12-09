#!/usr/bin/env bash
set -euo pipefail

# End-to-end live k3s test suite for sextant across Flux v2, Argo CD, and Rancher Fleet.
# Provisions:
#   1. A long-lived pull-through image registry container (k3s-registry at 10.38.47.250)
#      mirroring docker.io, ghcr.io, quay.io, and registry.k8s.io to eliminate rate limits.
#   2. A pre-baked stopped template VM (k3s-base-template) containing k3s, helm, DNS config,
#      registries.yaml, Smart HTTP Git server, and cached GitOps controller install bundles,
#      cloned per suite via fast btrfs CoW `incus copy`.
#   3. Ephemeral k3s VMs per GitOps method (k3s-flux, k3s-argocd, k3s-fleet) to deploy and
#      verify real reconciliation across Helm OCI, Helm HTTP, Git Helm, Kustomize, Raw YAML,
#      and cross-format conversions.

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RAW_VM_IMAGE="600d6f94f57b" # Cached Debian trixie arm64 VIRTUAL-MACHINE image
REGISTRY_CT_IMAGE="0384cfef8dbf" # Cached OpenSUSE tumbleweed arm64 CONTAINER image
REGISTRY_CT_NAME="k3s-registry"
REGISTRY_IP="10.38.47.250"
BASE_TEMPLATE_VM="k3s-base-template"

METHOD="all"
KEEP_VMS=0
PARALLEL=0
CONTINUE_ON_ERROR=0
REBUILD_BASE=0
TEARDOWN_INFRA=0
VM_MEMORY=""
VM_CPUS="4"
VM_DISK="20GiB"
TIMEOUT_SEC=360

usage() {
  cat <<'EOF'
Usage: scripts/e2e-k3s.sh [options]

Options:
  --method <all|flux|argocd|fleet>  Which GitOps suite(s) to run (default: all)
  --parallel                        Run selected suites concurrently (default: sequential, 4GiB/VM)
  --keep                            Keep ephemeral test VMs running after completion
  --continue-on-error               Continue running remaining tests/suites after a failure
  --rebuild-base                    Force rebuild of the k3s-base-template golden VM
  --teardown-infra                  Delete k3s-registry container and k3s-base-template VM, then exit
  --image <id-or-alias>             Override raw base VM image used when building golden image (default: 600d6f94f57b)
  --timeout <seconds>               Per-check reconciliation timeout (default: 360)
  -h, --help                        Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --method)
      METHOD="${2:-}"
      shift 2
      ;;
    --keep)
      KEEP_VMS=1
      shift
      ;;
    --parallel)
      PARALLEL=1
      shift
      ;;
    --continue-on-error)
      CONTINUE_ON_ERROR=1
      shift
      ;;
    --rebuild-base)
      REBUILD_BASE=1
      shift
      ;;
    --teardown-infra)
      TEARDOWN_INFRA=1
      shift
      ;;
    --image)
      RAW_VM_IMAGE="${2:-}"
      shift 2
      ;;
    --timeout)
      TIMEOUT_SEC="${2:-}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$METHOD" in
  all|flux|argocd|fleet) ;;
  *)
    echo "Invalid --method '$METHOD' (expected: all, flux, argocd, fleet)" >&2
    exit 2
    ;;
esac

if [[ "$TEARDOWN_INFRA" -eq 1 ]]; then
  echo "[teardown] Removing ephemeral VMs, $REGISTRY_CT_NAME, and $BASE_TEMPLATE_VM..."
  for vm in k3s-flux k3s-argocd k3s-fleet k3s-base-builder "$BASE_TEMPLATE_VM"; do
    incus delete -f "$vm" >/dev/null 2>&1 || true
  done
  incus delete -f "$REGISTRY_CT_NAME" >/dev/null 2>&1 || true
  incus image delete gitops-e2e-k3s-base >/dev/null 2>&1 || true
  echo "[teardown] Done."
  exit 0
fi

if [[ -z "$VM_MEMORY" ]]; then
  if [[ ( "$PARALLEL" -eq 1 || "$KEEP_VMS" -eq 1 ) && "$METHOD" == "all" ]]; then
    VM_MEMORY="2560MiB"
  else
    VM_MEMORY="4GiB"
  fi
fi

WORKDIR="$(mktemp -d /tmp/sextant-e2e.XXXXXX)"
BIN="$WORKDIR/sextant"
RESULTS_DIR="$WORKDIR/results"
mkdir -p "$RESULTS_DIR"

CREATED_VMS=()

cleanup() {
  local rc=$?
  incus delete -f k3s-base-builder >/dev/null 2>&1 || true
  if [[ "$KEEP_VMS" -eq 0 ]]; then
    for vm in "${CREATED_VMS[@]:-}"; do
      if incus info "$vm" >/dev/null 2>&1; then
        echo "[cleanup] Deleting ephemeral VM $vm..."
        incus delete -f "$vm" >/dev/null 2>&1 || true
      fi
    done
  else
    echo "[cleanup] --keep specified; retaining VMs: ${CREATED_VMS[*]:-none}"
  fi
  rm -rf "$WORKDIR"
  exit "$rc"
}
trap cleanup EXIT

log() {
  printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*"
}

fail_case() {
  local suite="$1"
  local case_name="$2"
  local msg="$3"
  log "FAIL [$suite/$case_name]: $msg"
  printf 'FAIL %s/%s: %s\n' "$suite" "$case_name" "$msg" >> "$RESULTS_DIR/$suite.results"
  if [[ "$CONTINUE_ON_ERROR" -eq 0 ]]; then
    return 1
  fi
  return 0
}

pass_case() {
  local suite="$1"
  local case_name="$2"
  log "PASS [$suite/$case_name]"
  printf 'PASS %s/%s\n' "$suite" "$case_name" >> "$RESULTS_DIR/$suite.results"
}

run_gt() {
  "$BIN" "$@"
}

vm_exec() {
  local vm="$1"
  shift
  incus exec "$vm" -- "$@"
}

vm_shell() {
  local vm="$1"
  local script="$2"
  incus exec "$vm" -- bash -euo pipefail -c "$script"
}

wait_for_condition() {
  local timeout="$1"
  shift
  local start
  start="$(date +%s)"
  while true; do
    if "$@"; then
      return 0
    fi
    local now
    now="$(date +%s)"
    if (( now - start >= timeout )); then
      return 1
    fi
    sleep 4
  done
}

# ==============================================================================
# Long-lived Pull-Through Image Registry Container (k3s-registry)
# ==============================================================================
ensure_registry_container() {
  local ct="$REGISTRY_CT_NAME"
  if incus info "$ct" >/dev/null 2>&1; then
    local state
    state="$(incus list "$ct" -f csv -c s | head -n1 || true)"
    if [[ "$state" != "RUNNING" ]]; then
      log "[$ct] Starting existing registry container..."
      incus start "$ct" >/dev/null
    fi
    if wait_for_condition 20 vm_exec "$ct" sh -c "command -v registry >/dev/null && ss -ltn | grep -q ':5001'" >/dev/null 2>&1; then
      log "[$ct] Pull-through registry already healthy at $REGISTRY_IP:5000..5004"
      return 0
    fi
    log "[$ct] Existing container incomplete; recreating..."
    incus delete -f "$ct" >/dev/null 2>&1 || true
  fi

  log "[$ct] Creating long-lived pull-through registry container ($REGISTRY_CT_IMAGE at $REGISTRY_IP)..."
  incus init "$REGISTRY_CT_IMAGE" "$ct" \
    -c limits.cpu=2 \
    -c limits.memory=1GiB \
    -d root,size=20GiB >/dev/null
  incus config device override "$ct" eth0 "ipv4.address=$REGISTRY_IP" >/dev/null
  incus start "$ct" >/dev/null

  wait_for_condition 60 vm_exec "$ct" true >/dev/null 2>&1
  incus exec "$ct" -- sh -eu -c '
    systemctl disable --now systemd-resolved >/dev/null 2>&1 || true
    rm -f /etc/resolv.conf
    printf "nameserver 1.1.1.1\nnameserver 8.8.8.8\n" > /etc/resolv.conf
    for i in $(seq 1 20); do
      if getent hosts github.com >/dev/null 2>&1; then
        break
      fi
      sleep 2
    done
    getent hosts github.com >/dev/null

    zypper --non-interactive --gpg-auto-import-keys refresh >/dev/null
    zypper --non-interactive install -y curl tar gzip ca-certificates iproute2 >/dev/null

    curl -fsSL https://github.com/distribution/distribution/releases/download/v2.8.3/registry_2.8.3_linux_arm64.tar.gz \
      -o /tmp/registry.tgz
    tar -xzf /tmp/registry.tgz -C /usr/local/bin registry
    chmod +x /usr/local/bin/registry
    rm -f /tmp/registry.tgz

    mkdir -p /etc/registry /var/lib/registry/local /var/lib/registry/docker /var/lib/registry/ghcr /var/lib/registry/quay /var/lib/registry/k8s

    cat > /etc/registry/config-5000.yml <<EOF
version: 0.1
log:
  fields:
    service: registry-local
storage:
  cache:
    blobdescriptor: inmemory
  filesystem:
    rootdirectory: /var/lib/registry/local
http:
  addr: :5000
  headers:
    X-Content-Type-Options: [nosniff]
EOF

    write_proxy_cfg() {
      port="$1"
      name="$2"
      remote="$3"
      cat > "/etc/registry/config-${port}.yml" <<EOF
version: 0.1
log:
  fields:
    service: registry-${name}
storage:
  cache:
    blobdescriptor: inmemory
  filesystem:
    rootdirectory: /var/lib/registry/${name}
http:
  addr: :${port}
  headers:
    X-Content-Type-Options: [nosniff]
proxy:
  remoteurl: ${remote}
EOF
    }

    write_proxy_cfg 5001 docker https://registry-1.docker.io
    write_proxy_cfg 5002 ghcr https://ghcr.io
    write_proxy_cfg 5003 quay https://quay.io
    write_proxy_cfg 5004 k8s https://registry.k8s.io

    cat > /etc/systemd/system/registry-cache@.service <<EOF
[Unit]
Description=OCI Pull-Through Registry Cache on port %i
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/registry serve /etc/registry/config-%i.yml
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
EOF

    systemctl daemon-reload
    for port in 5000 5001 5002 5003 5004; do
      systemctl enable --now "registry-cache@${port}.service"
    done
    for port in 5000 5001 5002 5003 5004; do
      for i in $(seq 1 20); do
        if curl -sf "http://127.0.0.1:${port}/v2/" >/dev/null; then
          break
        fi
        sleep 0.5
      done
      curl -sf "http://127.0.0.1:${port}/v2/" >/dev/null
    done
  '
  log "[$ct] Pull-through registry mirrors ready on $REGISTRY_IP:5000..5004"
}

# ==============================================================================
# Golden Pre-Baked VM Image (gitops-e2e-k3s-base)
# ==============================================================================
configure_git_and_server_inside_vm() {
  local vm="$1"
  vm_shell "$vm" '
    mkdir -p /srv/git /root/workloads-work
    git config --global user.email "e2e@sextant.local"
    git config --global user.name "E2E Automation"
    git config --global init.defaultBranch main

    git init --bare /srv/git/test-workloads.git >/dev/null
    git clone /srv/git/test-workloads.git /root/workloads-work >/dev/null 2>&1 || true
    cd /root/workloads-work
    git checkout -B main

    # 1. Kustomize app
    mkdir -p kustomize-app
    cat > kustomize-app/kustomization.yaml <<EOF
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - configmap.yaml
  - deployment.yaml
  - service.yaml
EOF
    cat > kustomize-app/configmap.yaml <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: kust-demo-cfg
data:
  MODE: kustomize
EOF
    cat > kustomize-app/deployment.yaml <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: kust-demo
spec:
  replicas: 1
  selector:
    matchLabels:
      app: kust-demo
  template:
    metadata:
      labels:
        app: kust-demo
    spec:
      containers:
        - name: pause
          image: registry.k8s.io/pause:3.10
EOF
    cat > kustomize-app/service.yaml <<EOF
apiVersion: v1
kind: Service
metadata:
  name: kust-demo
spec:
  selector:
    app: kust-demo
  ports:
    - port: 80
      targetPort: 80
EOF

    # 2. Raw YAML app (with nested subdirectory to verify recurse)
    mkdir -p raw-yaml-app/nested
    cat > raw-yaml-app/deployment.yaml <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: raw-demo
spec:
  replicas: 1
  selector:
    matchLabels:
      app: raw-demo
  template:
    metadata:
      labels:
        app: raw-demo
    spec:
      containers:
        - name: pause
          image: registry.k8s.io/pause:3.10
EOF
    cat > raw-yaml-app/nested/configmap.yaml <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: raw-nested-cfg
data:
  NESTED: "true"
EOF

    # 3. Git-hosted Helm chart
    mkdir -p helm-chart-app/templates
    cat > helm-chart-app/Chart.yaml <<EOF
apiVersion: v2
name: git-helm-demo
description: Minimal Git-hosted Helm chart for E2E tests
version: 0.1.0
appVersion: "1.0.0"
EOF
    cat > helm-chart-app/values.yaml <<EOF
replicaCount: 1
message: "from-git-helm"
EOF
    cat > helm-chart-app/templates/configmap.yaml <<EOF
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Release.Name }}-cfg
data:
  MESSAGE: {{ .Values.message | quote }}
EOF
    cat > helm-chart-app/templates/deployment.yaml <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ .Release.Name }}
spec:
  replicas: {{ .Values.replicaCount }}
  selector:
    matchLabels:
      app: {{ .Release.Name }}
  template:
    metadata:
      labels:
        app: {{ .Release.Name }}
    spec:
      containers:
        - name: pause
          image: registry.k8s.io/pause:3.10
EOF

    git add .
    git commit -m "Initial test workloads" >/dev/null
    git push -u origin main >/dev/null
    git --git-dir=/srv/git/test-workloads.git update-server-info

    cat > /usr/local/bin/git-http-server.py <<PYEOF
#!/usr/bin/env python3
import http.server
import os
import subprocess
import urllib.parse

GIT_ROOT = "/srv/git"
BACKEND = "/usr/lib/git-core/git-http-backend"

class GitHTTPHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self._handle()
    def do_POST(self):
        self._handle()
    def log_message(self, fmt, *args):
        pass
    def _handle(self):
        parsed = urllib.parse.urlsplit(self.path)
        if not parsed.path.startswith("/git/"):
            self.send_error(404)
            return
        rel_path = parsed.path[len("/git"):]
        length = int(self.headers.get("Content-Length") or "0")
        body = self.rfile.read(length) if length > 0 else b""
        env = os.environ.copy()
        env["GIT_PROJECT_ROOT"] = GIT_ROOT
        env["GIT_HTTP_EXPORT_ALL"] = "1"
        env["PATH_INFO"] = rel_path
        env["QUERY_STRING"] = parsed.query
        env["REQUEST_METHOD"] = self.command
        env["REMOTE_ADDR"] = self.client_address[0]
        if "Content-Type" in self.headers:
            env["CONTENT_TYPE"] = self.headers["Content-Type"]
        if length > 0:
            env["CONTENT_LENGTH"] = str(length)
        proc = subprocess.run([BACKEND], input=body, capture_output=True, env=env)
        raw = proc.stdout
        sep = b"\r\n\r\n" if b"\r\n\r\n" in raw else b"\n\n"
        if sep not in raw:
            self.send_response(500)
            self.end_headers()
            self.wfile.write(proc.stderr)
            return
        hdr_bytes, payload = raw.split(sep, 1)
        status_code = 200
        headers = []
        for line in hdr_bytes.decode("iso-8859-1").splitlines():
            if ":" not in line:
                continue
            k, v = line.split(":", 1)
            v = v.strip()
            if k.lower() == "status":
                status_code = int(v.split()[0])
            else:
                headers.append((k, v))
        self.send_response(status_code)
        for k, v in headers:
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(payload)

if __name__ == "__main__":
    server = http.server.ThreadingHTTPServer(("0.0.0.0", 30080), GitHTTPHandler)
    server.serve_forever()
PYEOF
    chmod +x /usr/local/bin/git-http-server.py

    cat > /etc/systemd/system/git-http-server.service <<UNIT
[Unit]
Description=Local Git Smart HTTP Server
After=network.target

[Service]
ExecStart=/usr/bin/python3 /usr/local/bin/git-http-server.py
Restart=always

[Install]
WantedBy=multi-user.target
UNIT
    systemctl daemon-reload
    systemctl enable git-http-server.service
  '
}

ensure_base_vm_image() {
  if [[ "$REBUILD_BASE" -eq 0 ]] && incus info "$BASE_TEMPLATE_VM" >/dev/null 2>&1; then
    local state
    state="$(incus list "$BASE_TEMPLATE_VM" -f csv -c s | head -n1 || true)"
    if [[ "$state" == "RUNNING" ]]; then
      incus stop "$BASE_TEMPLATE_VM" >/dev/null
    fi
    log "[base-template] Reusing cached stopped template VM '$BASE_TEMPLATE_VM'"
    return 0
  fi

  local builder="k3s-base-builder"
  log "[base-template] Building golden template VM '$BASE_TEMPLATE_VM' from $RAW_VM_IMAGE..."
  incus delete -f "$builder" "$BASE_TEMPLATE_VM" >/dev/null 2>&1 || true
  incus launch "$RAW_VM_IMAGE" "$builder" --vm \
    -c security.secureboot=false \
    -c limits.cpu=4 \
    -c limits.memory=4GiB \
    -d "root,size=$VM_DISK" >/dev/null

  wait_for_condition 120 vm_exec "$builder" true >/dev/null 2>&1

  # Prevent DHCP/systemd-resolved from clobbering /etc/resolv.conf with incusbr0 no-resolv dnsmasq
  vm_shell "$builder" "
    systemctl disable --now systemd-resolved >/dev/null 2>&1 || true
    rm -f /etc/resolv.conf
    printf 'nameserver 1.1.1.1\nnameserver 8.8.8.8\n' > /etc/resolv.conf
    mkdir -p /etc/dhcp/dhclient-enter-hooks.d
    cat > /etc/dhcp/dhclient-enter-hooks.d/keep-resolv <<'HOOK'
make_resolv_conf() { :; }
HOOK
    chmod +x /etc/dhcp/dhclient-enter-hooks.d/keep-resolv

    cat > /etc/systemd/system/e2e-dns.service <<'UNIT'
[Unit]
Description=Ensure upstream DNS resolvers on incusbr0
DefaultDependencies=no
After=network-pre.target
Before=network.target k3s.service

[Service]
Type=oneshot
ExecStart=/bin/sh -c 'rm -f /etc/resolv.conf && printf \"nameserver 1.1.1.1\nnameserver 8.8.8.8\n\" > /etc/resolv.conf'

[Install]
WantedBy=multi-user.target
UNIT
    systemctl enable e2e-dns.service >/dev/null

    for i in \$(seq 1 20); do
      if getent hosts github.com >/dev/null 2>&1; then
        break
      fi
      sleep 2
    done
    getent hosts github.com >/dev/null

    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq
    apt-get install -y -qq curl git python3 ca-certificates >/dev/null

    mkdir -p /etc/rancher/k3s
    cat > /etc/rancher/k3s/registries.yaml <<REG
mirrors:
  docker.io:
    endpoint:
      - \"http://${REGISTRY_IP}:5001\"
      - \"https://registry-1.docker.io\"
  ghcr.io:
    endpoint:
      - \"http://${REGISTRY_IP}:5002\"
      - \"https://ghcr.io\"
  quay.io:
    endpoint:
      - \"http://${REGISTRY_IP}:5003\"
      - \"https://quay.io\"
  registry.k8s.io:
    endpoint:
      - \"http://${REGISTRY_IP}:5004\"
      - \"https://registry.k8s.io\"
  \"${REGISTRY_IP}:5000\":
    endpoint:
      - \"http://${REGISTRY_IP}:5000\"
REG

    # Install k3s binary + unit without starting yet, so each cloned VM initializes its own certs/node
    curl -sfL https://get.k3s.io | INSTALL_K3S_SKIP_START=true INSTALL_K3S_EXEC='--disable=traefik --write-kubeconfig-mode=644' sh - >/dev/null

    # Install Helm v3
    curl -fsSL https://raw.githubusercontent.com/helm/helm/main/scripts/get-helm-3 | bash >/dev/null

    # Pre-fetch GitOps controller installation manifests & charts
    mkdir -p /opt/e2e-cache
    curl -fsSL https://github.com/fluxcd/flux2/releases/latest/download/install.yaml -o /opt/e2e-cache/flux-install.yaml
    curl -fsSL https://raw.githubusercontent.com/argoproj/argo-cd/stable/manifests/install.yaml -o /opt/e2e-cache/argocd-install.yaml
    helm repo add fleet https://rancher.github.io/fleet-helm-charts/ >/dev/null
    helm repo update >/dev/null
    helm pull fleet/fleet-crd --destination /opt/e2e-cache >/dev/null
    helm pull fleet/fleet --destination /opt/e2e-cache >/dev/null
    mv /opt/e2e-cache/fleet-crd-[0-9]*.tgz /opt/e2e-cache/fleet-crd.tgz
    mv /opt/e2e-cache/fleet-[0-9]*.tgz /opt/e2e-cache/fleet.tgz
  "

  configure_git_and_server_inside_vm "$builder"

  vm_shell "$builder" '
    apt-get clean
    rm -rf /var/lib/apt/lists/* /tmp/*
    truncate -s 0 /etc/machine-id
    sync
  '

  log "[base-template] Stopping $builder and promoting to '$BASE_TEMPLATE_VM'..."
  incus stop "$builder" >/dev/null
  incus rename "$builder" "$BASE_TEMPLATE_VM" >/dev/null
  log "[base-template] Ready: '$BASE_TEMPLATE_VM'"
}

bootstrap_k3s_vm() {
  local vm="$1"
  log "[$vm] Cloning VM from '$BASE_TEMPLATE_VM' (cpu=$VM_CPUS, mem=$VM_MEMORY)..."
  incus delete -f "$vm" >/dev/null 2>&1 || true
  incus copy "$BASE_TEMPLATE_VM" "$vm" >/dev/null
  incus config set "$vm" limits.cpu="$VM_CPUS" limits.memory="$VM_MEMORY" >/dev/null
  incus start "$vm" >/dev/null

  log "[$vm] Waiting for Incus VM agent..."
  if ! wait_for_condition 120 vm_exec "$vm" true >/dev/null 2>&1; then
    echo "[$vm] Timed out waiting for Incus VM agent" >&2
    return 1
  fi

  local vm_ip=""
  for _ in $(seq 1 30); do
    vm_ip="$(incus list "$vm" -f csv -c 4 | awk -F' ' '{print $1}' | head -n1 || true)"
    if [[ -n "$vm_ip" ]]; then
      break
    fi
    sleep 2
  done
  if [[ -z "$vm_ip" ]]; then
    echo "[$vm] Failed to obtain IPv4 address" >&2
    return 1
  fi

  log "[$vm] IPv4=$vm_ip; waiting for k3s + CoreDNS + Smart HTTP Git server..."
  vm_shell "$vm" "
    if ! grep -q '1.1.1.1' /etc/resolv.conf 2>/dev/null; then
      rm -f /etc/resolv.conf
      printf 'nameserver 1.1.1.1\nnameserver 8.8.8.8\n' > /etc/resolv.conf
    fi
    systemctl start k3s >/dev/null 2>&1 || true
    systemctl start git-http-server >/dev/null 2>&1 || true

    for i in \$(seq 1 60); do
      if kubectl get nodes 2>/dev/null | grep -q ' Ready '; then
        break
      fi
      sleep 2
    done
    kubectl get nodes
    for i in \$(seq 1 60); do
      if kubectl get pods -n kube-system -l k8s-app=kube-dns --no-headers 2>/dev/null | grep -q 'Running'; then
        break
      fi
      sleep 2
    done
    kubectl wait --for=condition=Ready pods -n kube-system -l k8s-app=kube-dns --timeout=120s

    for i in \$(seq 1 20); do
      if git clone http://$vm_ip:30080/git/test-workloads.git /tmp/verify-clone >/dev/null 2>&1; then
        rm -rf /tmp/verify-clone
        exit 0
      fi
      sleep 0.5
    done
    echo 'git-http-server did not become reachable on $vm_ip:30080' >&2
    exit 1
  "

  echo "$vm_ip" > "$WORKDIR/$vm.ip"
  log "[$vm] Ready (k3s + Smart HTTP Git server at http://$vm_ip:30080/git/test-workloads.git)"
}

kubectl_apply_dir() {
  local vm="$1"
  local local_dir="$2"
  local remote_dir="/tmp/e2e-apply/$(basename "$local_dir")-$$-$RANDOM"
  vm_exec "$vm" mkdir -p "$remote_dir"
  for f in "$local_dir"/*.yaml; do
    [[ -e "$f" ]] || continue
    incus file push "$f" "$vm$remote_dir/$(basename "$f")" >/dev/null
  done
  if [[ -f "$local_dir/namespace.yaml" ]]; then
    vm_exec "$vm" kubectl apply -f "$remote_dir/namespace.yaml"
  fi
  for f in "$local_dir"/*.yaml; do
    [[ -e "$f" ]] || continue
    local base
    base="$(basename "$f")"
    if [[ "$base" == "namespace.yaml" || "$base" == "kustomization.yaml" ]]; then
      continue
    fi
    vm_exec "$vm" kubectl apply -f "$remote_dir/$base"
  done
}

push_bundle_to_vm_git() {
  local vm="$1"
  local local_dir="$2"
  local repo_subdir="$3"
  vm_exec "$vm" mkdir -p "/root/workloads-work/$repo_subdir"
  tar --exclude='gitrepo.yaml' --exclude='flux-kustomization.yaml' -C "$local_dir" -cf - . | \
    incus exec "$vm" -- tar -C "/root/workloads-work/$repo_subdir" -xf -
  vm_shell "$vm" "
    cd /root/workloads-work
    git add '$repo_subdir'
    if ! git diff --cached --quiet; then
      git commit -m 'Add bundle $repo_subdir' >/dev/null
      git push origin main >/dev/null
      git --git-dir=/srv/git/test-workloads.git update-server-info
    fi
  "
}

# ==============================================================================
# Suite 1: Flux v2
# ==============================================================================
flux_ready_check() {
  local vm="$1"
  local kind="$2"
  local name="$3"
  local ns="$4"
  local status
  status="$(vm_exec "$vm" kubectl get "$kind" "$name" -n "$ns" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  [[ "$status" == "True" ]]
}

dump_flux_diag() {
  local vm="$1"
  local ns="$2"
  vm_shell "$vm" "
    kubectl get gitrepository,helmrepository,ocirepository,helmrelease,kustomization -A || true
    kubectl get pods -n '$ns' -o wide || true
    kubectl describe helmrelease -n flux-system || true
    kubectl describe kustomization -n flux-system || true
  " >&2 || true
}

run_flux_suite() {
  local vm="k3s-flux"
  local suite="flux"
  : > "$RESULTS_DIR/$suite.results"
  bootstrap_k3s_vm "$vm"
  local vm_ip
  vm_ip="$(cat "$WORKDIR/$vm.ip")"
  local git_url="http://${vm_ip}:30080/git/test-workloads.git"

  log "[$vm] Installing Flux v2 controllers from cached manifest..."
  vm_shell "$vm" '
    kubectl apply --server-side -f /opt/e2e-cache/flux-install.yaml >/dev/null
    kubectl wait --for=condition=Available deployment -n flux-system --all --timeout=240s
  '

  local out_root="$WORKDIR/manifests/$suite"
  mkdir -p "$out_root"

  # Case 1: OCI Helm chart (podinfo) via modern OCIRepository + chartRef
  local c1="$out_root/podinfo-oci"
  run_gt generate --to flux \
    --chart oci://ghcr.io/stefanprodan/charts/podinfo \
    --version 6.17.0 \
    --name podinfo-oci \
    -n flux-oci \
    --include-namespace \
    --set replicaCount=1 \
    --set ui.message=hello-flux-oci \
    -o "$c1"
  run_gt validate "$c1"
  kubectl_apply_dir "$vm" "$c1"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" helmrelease podinfo-oci flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n flux-oci --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "oci-helm-podinfo"
  else
    dump_flux_diag "$vm" flux-oci
    fail_case "$suite" "oci-helm-podinfo" "HelmRelease podinfo-oci or deployment did not become Ready"
  fi

  # Case 2: Legacy OCI HelmRepository mode (--flux-legacy-oci)
  local c2="$out_root/podinfo-oci-legacy"
  run_gt generate --to flux \
    --chart oci://ghcr.io/stefanprodan/charts/podinfo \
    --version 6.17.0 \
    --name podinfo-legacy \
    -n flux-oci-legacy \
    --include-namespace \
    --flux-legacy-oci \
    --set replicaCount=1 \
    -o "$c2"
  run_gt validate "$c2"
  kubectl_apply_dir "$vm" "$c2"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" helmrelease podinfo-legacy flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n flux-oci-legacy --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "oci-legacy-helmrepo"
  else
    dump_flux_diag "$vm" flux-oci-legacy
    fail_case "$suite" "oci-legacy-helmrepo" "Legacy HelmRepository OCI HelmRelease did not become Ready"
  fi

  # Case 3: HTTP Helm repo (kube-state-metrics)
  local c3="$out_root/ksm-http"
  run_gt generate --to flux \
    --repo https://prometheus-community.github.io/helm-charts \
    --chart kube-state-metrics \
    --version 9.0.1 \
    --name ksm-http \
    -n flux-http \
    --include-namespace \
    --set replicas=1 \
    -o "$c3"
  run_gt validate "$c3"
  kubectl_apply_dir "$vm" "$c3"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" helmrelease ksm-http flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n flux-http --all --timeout=120s >/dev/null 2>&1; then
    pass_case "$suite" "http-helm-kube-state-metrics"
  else
    dump_flux_diag "$vm" flux-http
    fail_case "$suite" "http-helm-kube-state-metrics" "HTTP HelmRelease ksm-http did not become Ready"
  fi

  # Case 4: Git-hosted Helm chart
  local c4="$out_root/git-helm"
  run_gt generate --to flux \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path helm-chart-app \
    --name git-helm-flux \
    -n flux-git-helm \
    --include-namespace \
    --set replicaCount=1 \
    -o "$c4"
  run_gt validate "$c4"
  kubectl_apply_dir "$vm" "$c4"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" helmrelease git-helm-flux flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n flux-git-helm --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "git-helm-chart"
  else
    dump_flux_diag "$vm" flux-git-helm
    fail_case "$suite" "git-helm-chart" "Git-hosted Helm chart HelmRelease did not become Ready"
  fi

  # Case 5: Git-hosted Kustomize workload
  local c5="$out_root/git-kustomize"
  run_gt generate --to flux \
    --workload kustomize \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path kustomize-app \
    --name kust-flux \
    -n flux-kust \
    --include-namespace \
    --kustomize-name-prefix flx- \
    -o "$c5"
  run_gt validate "$c5"
  kubectl_apply_dir "$vm" "$c5"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" kustomization kust-flux flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment/flx-kust-demo -n flux-kust --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "git-kustomize"
  else
    dump_flux_diag "$vm" flux-kust
    fail_case "$suite" "git-kustomize" "Flux Kustomization kust-flux did not become Ready"
  fi

  # Case 6: Git-hosted Raw YAML workload
  local c6="$out_root/git-raw-yaml"
  run_gt generate --to flux \
    --workload yaml \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path raw-yaml-app \
    --name raw-flux \
    -n flux-raw \
    --include-namespace \
    -o "$c6"
  run_gt validate "$c6"
  kubectl_apply_dir "$vm" "$c6"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" kustomization raw-flux flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment/raw-demo -n flux-raw --timeout=90s >/dev/null 2>&1 &&
     vm_exec "$vm" kubectl get configmap raw-nested-cfg -n flux-raw >/dev/null 2>&1; then
    pass_case "$suite" "git-raw-yaml"
  else
    dump_flux_diag "$vm" flux-raw
    fail_case "$suite" "git-raw-yaml" "Flux raw YAML Kustomization raw-flux did not become Ready"
  fi

  # Case 7: Cross-format convert (Argo CD -> Flux)
  local src_argo="$out_root/src-argo"
  local c7="$out_root/convert-argo-to-flux"
  run_gt generate --to argocd \
    --repo https://stefanprodan.github.io/podinfo \
    --chart podinfo \
    --version 6.17.0 \
    --name conv-argo-flux \
    -n flux-conv-argo \
    --set replicaCount=1 \
    -o "$src_argo"
  run_gt convert --from "$src_argo" --to flux --include-namespace -o "$c7"
  run_gt validate "$c7"
  kubectl_apply_dir "$vm" "$c7"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" helmrelease conv-argo-flux flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n flux-conv-argo --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "convert-argocd-to-flux"
  else
    dump_flux_diag "$vm" flux-conv-argo
    fail_case "$suite" "convert-argocd-to-flux" "Converted Argo->Flux HelmRelease did not become Ready"
  fi

  # Case 8: Cross-format convert (Fleet HelmOp -> Flux)
  local src_hop="$out_root/src-helmop"
  local c8="$out_root/convert-helmop-to-flux"
  run_gt generate --to fleet-helmop \
    --chart oci://ghcr.io/stefanprodan/charts/podinfo \
    --version 6.17.0 \
    --name conv-hop-flux \
    -n flux-conv-hop \
    --set replicaCount=1 \
    -o "$src_hop"
  run_gt convert --from "$src_hop" --to flux --include-namespace -o "$c8"
  run_gt validate "$c8"
  kubectl_apply_dir "$vm" "$c8"
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" helmrelease conv-hop-flux flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n flux-conv-hop --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "convert-helmop-to-flux"
  else
    dump_flux_diag "$vm" flux-conv-hop
    fail_case "$suite" "convert-helmop-to-flux" "Converted HelmOp->Flux HelmRelease did not become Ready"
  fi

  # Case 9: Full repo-bootstrapped GitOps workflow (--include-kustomization + --register-parent-kustomization + --flux-kustomization)
  local boot_root="$out_root/repo-boot/clusters/local/apps"
  local c9="$boot_root/gitops-podinfo"
  mkdir -p "$boot_root"
  cat > "$boot_root/kustomization.yaml" <<'EOF'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources: []
EOF
  run_gt generate --to flux \
    --repo https://stefanprodan.github.io/podinfo \
    --chart podinfo \
    --version 6.17.0 \
    --name gitops-podinfo \
    -n flux-gitops-boot \
    --include-namespace \
    --include-kustomization \
    --register-parent-kustomization \
    --flux-kustomization \
    --flux-git-source flux-system \
    --flux-kustomization-path ./clusters/local/apps \
    --set replicaCount=1 \
    -o "$c9"
  run_gt validate "$c9"
  push_bundle_to_vm_git "$vm" "$boot_root" "clusters/local/apps"

  cat > "$out_root/repo-boot/flux-system-gitrepo.yaml" <<EOF
apiVersion: source.toolkit.fluxcd.io/v1
kind: GitRepository
metadata:
  name: flux-system
  namespace: flux-system
spec:
  interval: 1m
  url: $git_url
  ref:
    branch: main
EOF
  incus file push "$out_root/repo-boot/flux-system-gitrepo.yaml" "$vm/tmp/flux-system-gitrepo.yaml" >/dev/null
  incus file push "$c9/flux-kustomization.yaml" "$vm/tmp/gitops-podinfo-kust.yaml" >/dev/null
  vm_exec "$vm" kubectl apply -f /tmp/flux-system-gitrepo.yaml
  vm_exec "$vm" kubectl apply -f /tmp/gitops-podinfo-kust.yaml
  if wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" kustomization gitops-podinfo flux-system &&
     wait_for_condition "$TIMEOUT_SEC" flux_ready_check "$vm" helmrelease gitops-podinfo flux-system &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n flux-gitops-boot --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "gitops-repo-bootstrap-flux"
  else
    dump_flux_diag "$vm" flux-gitops-boot
    fail_case "$suite" "gitops-repo-bootstrap-flux" "Repo-bootstrapped Flux Kustomization/HelmRelease gitops-podinfo did not become Ready"
  fi
}

# ==============================================================================
# Suite 2: Argo CD
# ==============================================================================
argo_ready_check() {
  local vm="$1"
  local name="$2"
  local sync health
  sync="$(vm_exec "$vm" kubectl get application "$name" -n argocd -o jsonpath='{.status.sync.status}' 2>/dev/null || true)"
  health="$(vm_exec "$vm" kubectl get application "$name" -n argocd -o jsonpath='{.status.health.status}' 2>/dev/null || true)"
  [[ "$sync" == "Synced" && "$health" == "Healthy" ]]
}

dump_argo_diag() {
  local vm="$1"
  local name="$2"
  local ns="$3"
  vm_shell "$vm" "
    kubectl get applications -n argocd -o wide || true
    kubectl describe application '$name' -n argocd || true
    kubectl get pods -n '$ns' -o wide || true
  " >&2 || true
}

run_argocd_suite() {
  local vm="k3s-argocd"
  local suite="argocd"
  : > "$RESULTS_DIR/$suite.results"
  bootstrap_k3s_vm "$vm"
  local vm_ip
  vm_ip="$(cat "$WORKDIR/$vm.ip")"
  local git_url="http://${vm_ip}:30080/git/test-workloads.git"

  log "[$vm] Installing Argo CD from cached manifest..."
  vm_shell "$vm" '
    kubectl create namespace argocd --dry-run=client -o yaml | kubectl apply -f -
    kubectl apply -n argocd --server-side -f /opt/e2e-cache/argocd-install.yaml >/dev/null
    kubectl wait --for=condition=Available deployment -n argocd --all --timeout=300s
  '

  local out_root="$WORKDIR/manifests/$suite"
  mkdir -p "$out_root"

  # Case 1: HTTP Helm repo (podinfo)
  local c1="$out_root/podinfo-http"
  run_gt generate --to argocd \
    --repo https://stefanprodan.github.io/podinfo \
    --chart podinfo \
    --version 6.17.0 \
    --name podinfo-http \
    -n argo-http \
    --set replicaCount=1 \
    --set ui.message=hello-argo-http \
    -o "$c1"
  run_gt validate "$c1"
  kubectl_apply_dir "$vm" "$c1"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" podinfo-http; then
    pass_case "$suite" "http-helm-podinfo"
  else
    dump_argo_diag "$vm" podinfo-http argo-http
    fail_case "$suite" "http-helm-podinfo" "Application podinfo-http did not reach Synced+Healthy"
  fi

  # Case 2: HTTP Helm repo (kube-state-metrics)
  local c2="$out_root/ksm-http"
  run_gt generate --to argocd \
    --repo https://prometheus-community.github.io/helm-charts \
    --chart kube-state-metrics \
    --version 9.0.1 \
    --name ksm-http \
    -n argo-ksm \
    --set replicas=1 \
    -o "$c2"
  run_gt validate "$c2"
  kubectl_apply_dir "$vm" "$c2"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" ksm-http; then
    pass_case "$suite" "http-helm-kube-state-metrics"
  else
    dump_argo_diag "$vm" ksm-http argo-ksm
    fail_case "$suite" "http-helm-kube-state-metrics" "Application ksm-http did not reach Synced+Healthy"
  fi

  # Case 3: OCI Helm chart (podinfo) WITHOUT --argo-repo-secret (testing anonymous OCI!)
  local c3="$out_root/podinfo-oci-anon"
  run_gt generate --to argocd \
    --chart oci://ghcr.io/stefanprodan/charts/podinfo \
    --version 6.17.0 \
    --name podinfo-oci-anon \
    -n argo-oci-anon \
    --set replicaCount=1 \
    -o "$c3"
  run_gt validate "$c3"
  kubectl_apply_dir "$vm" "$c3"
  if wait_for_condition 120 argo_ready_check "$vm" podinfo-oci-anon; then
    pass_case "$suite" "oci-helm-podinfo-no-secret"
  else
    dump_argo_diag "$vm" podinfo-oci-anon argo-oci-anon
    fail_case "$suite" "oci-helm-podinfo-no-secret" "OCI Application without repo-secret did not reach Synced+Healthy"
  fi

  # Case 4: OCI Helm chart (podinfo) WITH --argo-repo-secret
  local c4="$out_root/podinfo-oci-secret"
  run_gt generate --to argocd \
    --chart oci://ghcr.io/stefanprodan/charts/podinfo \
    --version 6.17.0 \
    --name podinfo-oci-sec \
    -n argo-oci-sec \
    --argo-repo-secret \
    --set replicaCount=1 \
    -o "$c4"
  run_gt validate "$c4"
  kubectl_apply_dir "$vm" "$c4"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" podinfo-oci-sec; then
    pass_case "$suite" "oci-helm-podinfo-with-secret"
  else
    dump_argo_diag "$vm" podinfo-oci-sec argo-oci-sec
    fail_case "$suite" "oci-helm-podinfo-with-secret" "OCI Application with repo-secret did not reach Synced+Healthy"
  fi

  # Case 5: Git-hosted Helm chart
  local c5="$out_root/git-helm"
  run_gt generate --to argocd \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path helm-chart-app \
    --name git-helm-argo \
    -n argo-git-helm \
    --set replicaCount=1 \
    -o "$c5"
  run_gt validate "$c5"
  kubectl_apply_dir "$vm" "$c5"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" git-helm-argo; then
    pass_case "$suite" "git-helm-chart"
  else
    dump_argo_diag "$vm" git-helm-argo argo-git-helm
    fail_case "$suite" "git-helm-chart" "Git-hosted Helm Application did not reach Synced+Healthy"
  fi

  # Case 6: Git-hosted Kustomize workload
  local c6="$out_root/git-kustomize"
  run_gt generate --to argocd \
    --workload kustomize \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path kustomize-app \
    --name kust-argo \
    -n argo-kust \
    --kustomize-name-prefix arg- \
    -o "$c6"
  run_gt validate "$c6"
  kubectl_apply_dir "$vm" "$c6"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" kust-argo &&
     vm_exec "$vm" kubectl get deployment arg-kust-demo -n argo-kust >/dev/null 2>&1; then
    pass_case "$suite" "git-kustomize"
  else
    dump_argo_diag "$vm" kust-argo argo-kust
    fail_case "$suite" "git-kustomize" "Kustomize Application kust-argo did not reach Synced+Healthy"
  fi

  # Case 7: Git-hosted Raw YAML workload (--yaml-recurse)
  local c7="$out_root/git-raw-yaml"
  run_gt generate --to argocd \
    --workload yaml \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path raw-yaml-app \
    --name raw-argo \
    -n argo-raw \
    --yaml-recurse \
    -o "$c7"
  run_gt validate "$c7"
  kubectl_apply_dir "$vm" "$c7"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" raw-argo &&
     vm_exec "$vm" kubectl get configmap raw-nested-cfg -n argo-raw >/dev/null 2>&1; then
    pass_case "$suite" "git-raw-yaml-recurse"
  else
    dump_argo_diag "$vm" raw-argo argo-raw
    fail_case "$suite" "git-raw-yaml-recurse" "Raw YAML Application raw-argo did not reach Synced+Healthy"
  fi

  # Case 8: Cross-format convert (Flux -> Argo CD)
  local src_flux="$out_root/src-flux"
  local c8="$out_root/convert-flux-to-argo"
  run_gt generate --to flux \
    --repo https://stefanprodan.github.io/podinfo \
    --chart podinfo \
    --version 6.17.0 \
    --name conv-flux-argo \
    -n argo-conv-flux \
    --set replicaCount=1 \
    -o "$src_flux"
  run_gt convert --from "$src_flux" --to argocd -o "$c8"
  run_gt validate "$c8"
  kubectl_apply_dir "$vm" "$c8"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" conv-flux-argo; then
    pass_case "$suite" "convert-flux-to-argo"
  else
    dump_argo_diag "$vm" conv-flux-argo argo-conv-flux
    fail_case "$suite" "convert-flux-to-argo" "Converted Flux->Argo Application did not reach Synced+Healthy"
  fi

  # Case 9: Full App-of-Apps GitOps bootstrap (--include-kustomization + --register-parent-kustomization)
  local apps_root="$out_root/app-of-apps/clusters/argo-apps"
  local c9_child="$apps_root/gitops-argo-child"
  local c9_root="$out_root/app-of-apps/root"
  mkdir -p "$apps_root"
  cat > "$apps_root/kustomization.yaml" <<'EOF'
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources: []
EOF
  run_gt generate --to argocd \
    --repo https://stefanprodan.github.io/podinfo \
    --chart podinfo \
    --version 6.17.0 \
    --name gitops-argo-child \
    -n argo-gitops-child \
    --include-kustomization \
    --register-parent-kustomization \
    --set replicaCount=1 \
    -o "$c9_child"
  run_gt validate "$c9_child"
  push_bundle_to_vm_git "$vm" "$apps_root" "clusters/argo-apps"

  run_gt generate --to argocd \
    --workload kustomize \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path clusters/argo-apps \
    --name argo-root-apps \
    -n argocd \
    -o "$c9_root"
  run_gt validate "$c9_root"
  kubectl_apply_dir "$vm" "$c9_root"
  if wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" argo-root-apps &&
     wait_for_condition "$TIMEOUT_SEC" argo_ready_check "$vm" gitops-argo-child; then
    pass_case "$suite" "gitops-app-of-apps-bootstrap"
  else
    dump_argo_diag "$vm" gitops-argo-child argo-gitops-child
    fail_case "$suite" "gitops-app-of-apps-bootstrap" "App-of-Apps argo-root-apps / gitops-argo-child did not reach Synced+Healthy"
  fi
}

# ==============================================================================
# Suite 3: Rancher Fleet (HelmOp + fleet.yaml/GitRepo)
# ==============================================================================
fleet_helmop_ready_check() {
  local vm="$1"
  local name="$2"
  local ns="$3"
  local target_ns="$4"
  local ready
  ready="$(vm_exec "$vm" kubectl get bundle -n "$ns" -l "fleet.cattle.io/fleet-helm-name=$name" -o jsonpath='{.items[0].status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  if [[ "$ready" != "True" ]]; then
    ready="$(vm_exec "$vm" kubectl get bundle -n "$ns" "helmop-$name" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  fi
  if [[ "$ready" != "True" ]]; then
    return 1
  fi
  local dep_count
  dep_count="$(vm_exec "$vm" kubectl get deployments -n "$target_ns" --no-headers 2>/dev/null | wc -l || echo 0)"
  [[ "$dep_count" -gt 0 ]]
}

fleet_gitrepo_ready_check() {
  local vm="$1"
  local name="$2"
  local ns="$3"
  local target_ns="$4"
  local ready
  ready="$(vm_exec "$vm" kubectl get gitrepo "$name" -n "$ns" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  if [[ "$ready" != "True" ]]; then
    return 1
  fi
  local disp_ready
  disp_ready="$(vm_exec "$vm" kubectl get gitrepo "$name" -n "$ns" -o jsonpath='{.status.display.readyBundleDeployments}' 2>/dev/null || true)"
  [[ "$disp_ready" == "1/1" ]] || return 1
  local res_count
  res_count="$(vm_exec "$vm" kubectl get deployments -n "$target_ns" --no-headers 2>/dev/null | wc -l || echo 0)"
  [[ "$res_count" -gt 0 ]]
}

dump_fleet_diag() {
  local vm="$1"
  local target_ns="$2"
  vm_shell "$vm" "
    kubectl get clusters.fleet.cattle.io -A || true
    kubectl get helmop,gitrepo,bundle,bundledeployment -A || true
    kubectl describe helmop -A || true
    kubectl describe gitrepo -A || true
    kubectl describe bundle -A || true
    kubectl get pods -n '$target_ns' -o wide || true
  " >&2 || true
}

run_fleet_suite() {
  local vm="k3s-fleet"
  local suite="fleet"
  : > "$RESULTS_DIR/$suite.results"
  bootstrap_k3s_vm "$vm"
  local vm_ip
  vm_ip="$(cat "$WORKDIR/$vm.ip")"
  local git_url="http://${vm_ip}:30080/git/test-workloads.git"

  log "[$vm] Installing Rancher Fleet from cached Helm charts..."
  vm_shell "$vm" '
    KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm upgrade --install --create-namespace -n cattle-fleet-system fleet-crd /opt/e2e-cache/fleet-crd.tgz --wait >/dev/null
    KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm upgrade --install --create-namespace -n cattle-fleet-system fleet /opt/e2e-cache/fleet.tgz --wait >/dev/null
    kubectl wait --for=condition=Available deployment -n cattle-fleet-system --all --timeout=240s
    for i in $(seq 1 60); do
      if kubectl get clusters.fleet.cattle.io -n fleet-local local -o jsonpath="{.status.conditions[?(@.type==\"Ready\")].status}" 2>/dev/null | grep -q "True"; then
        break
      fi
      sleep 3
    done
    kubectl get clusters.fleet.cattle.io -A
  '

  local out_root="$WORKDIR/manifests/$suite"
  mkdir -p "$out_root"

  # Case 1: Fleet HelmOp OCI (testing default generate WITHOUT explicit --fleet-target!)
  local c1="$out_root/helmop-podinfo-oci"
  run_gt generate --to fleet-helmop \
    --chart oci://ghcr.io/stefanprodan/charts/podinfo \
    --version 6.17.0 \
    --name hop-podinfo-oci \
    -n fleet-hop-oci \
    --controller-namespace fleet-local \
    --set replicaCount=1 \
    -o "$c1"
  run_gt validate "$c1"
  kubectl_apply_dir "$vm" "$c1"
  if wait_for_condition 120 fleet_helmop_ready_check "$vm" hop-podinfo-oci fleet-local fleet-hop-oci &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n fleet-hop-oci --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "helmop-oci-podinfo"
  else
    dump_fleet_diag "$vm" fleet-hop-oci
    fail_case "$suite" "helmop-oci-podinfo" "HelmOp hop-podinfo-oci did not reconcile to Ready"
  fi

  # Case 2: Fleet HelmOp HTTP Helm repo (kube-state-metrics) with --fleet-target all
  local c2="$out_root/helmop-ksm-http"
  run_gt generate --to fleet-helmop \
    --repo https://prometheus-community.github.io/helm-charts \
    --chart kube-state-metrics \
    --version 9.0.1 \
    --name hop-ksm-http \
    -n fleet-hop-ksm \
    --controller-namespace fleet-local \
    --fleet-target all \
    --set replicas=1 \
    -o "$c2"
  run_gt validate "$c2"
  kubectl_apply_dir "$vm" "$c2"
  if wait_for_condition "$TIMEOUT_SEC" fleet_helmop_ready_check "$vm" hop-ksm-http fleet-local fleet-hop-ksm &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n fleet-hop-ksm --all --timeout=120s >/dev/null 2>&1; then
    pass_case "$suite" "helmop-http-kube-state-metrics"
  else
    dump_fleet_diag "$vm" fleet-hop-ksm
    fail_case "$suite" "helmop-http-kube-state-metrics" "HelmOp hop-ksm-http did not reconcile to Ready"
  fi

  # Case 3: Fleet bundle (fleet.yaml + values.yaml + gitrepo.yaml) for HTTP Helm chart
  local c3="$out_root/bundle-podinfo-http"
  run_gt generate --to fleet \
    --repo https://stefanprodan.github.io/podinfo \
    --chart podinfo \
    --version 6.17.0 \
    --name bundle-podinfo \
    -n fleet-bundle-http \
    --controller-namespace fleet-local \
    --fleet-gitrepo \
    --fleet-gitrepo-url "$git_url" \
    --fleet-git-branch main \
    --fleet-bundle-path bundles/podinfo-http \
    --fleet-separate-values \
    --set replicaCount=1 \
    --set ui.message=hello-fleet-bundle \
    -o "$c3"
  run_gt validate "$c3"
  push_bundle_to_vm_git "$vm" "$c3" "bundles/podinfo-http"
  incus file push "$c3/gitrepo.yaml" "$vm/tmp/gitrepo-podinfo.yaml" >/dev/null
  vm_exec "$vm" kubectl apply -f /tmp/gitrepo-podinfo.yaml
  if wait_for_condition "$TIMEOUT_SEC" fleet_gitrepo_ready_check "$vm" bundle-podinfo fleet-local fleet-bundle-http &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n fleet-bundle-http --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "bundle-http-helm-gitrepo"
  else
    dump_fleet_diag "$vm" fleet-bundle-http
    fail_case "$suite" "bundle-http-helm-gitrepo" "Fleet GitRepo bundle-podinfo did not reconcile to Ready"
  fi

  # Case 4: Fleet bundle (fleet.yaml + gitrepo.yaml) for Kustomize workload
  local c4="$out_root/bundle-kustomize"
  run_gt generate --to fleet \
    --workload kustomize \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path kustomize-app \
    --name bundle-kust \
    -n fleet-bundle-kust \
    --controller-namespace fleet-local \
    --fleet-gitrepo \
    --fleet-bundle-path kustomize-app \
    -o "$c4"
  run_gt validate "$c4"
  push_bundle_to_vm_git "$vm" "$c4" "kustomize-app"
  incus file push "$c4/gitrepo.yaml" "$vm/tmp/gitrepo-kust.yaml" >/dev/null
  vm_exec "$vm" kubectl apply -f /tmp/gitrepo-kust.yaml
  if wait_for_condition "$TIMEOUT_SEC" fleet_gitrepo_ready_check "$vm" bundle-kust fleet-local fleet-bundle-kust &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment/kust-demo -n fleet-bundle-kust --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "bundle-kustomize-gitrepo"
  else
    dump_fleet_diag "$vm" fleet-bundle-kust
    fail_case "$suite" "bundle-kustomize-gitrepo" "Fleet Kustomize GitRepo bundle-kust did not reconcile to Ready"
  fi

  # Case 5: Cross-format convert (Flux OCI HelmRelease -> Fleet HelmOp)
  local src_flux="$out_root/src-flux"
  local c5="$out_root/convert-flux-to-helmop"
  run_gt generate --to flux \
    --chart oci://ghcr.io/stefanprodan/charts/podinfo \
    --version 6.17.0 \
    --name conv-flux-hop \
    -n fleet-conv-hop \
    --set replicaCount=1 \
    -o "$src_flux"
  run_gt convert --from "$src_flux" --to fleet-helmop --controller-namespace fleet-local -o "$c5"
  run_gt validate "$c5"
  kubectl_apply_dir "$vm" "$c5"
  if wait_for_condition 120 fleet_helmop_ready_check "$vm" conv-flux-hop fleet-local fleet-conv-hop &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n fleet-conv-hop --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "convert-flux-to-helmop"
  else
    dump_fleet_diag "$vm" fleet-conv-hop
    fail_case "$suite" "convert-flux-to-helmop" "Converted Flux->HelmOp did not reconcile to Ready"
  fi

  # Case 6: Fleet bundle (fleet.yaml + gitrepo.yaml) for Git-hosted Helm chart
  local c6="$out_root/bundle-git-helm"
  run_gt generate --to fleet \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path helm-chart-app \
    --name bundle-git-helm \
    -n fleet-bundle-git-helm \
    --controller-namespace fleet-local \
    --fleet-gitrepo \
    --fleet-bundle-path helm-chart-app \
    --set replicaCount=1 \
    -o "$c6"
  run_gt validate "$c6"
  push_bundle_to_vm_git "$vm" "$c6" "helm-chart-app"
  incus file push "$c6/gitrepo.yaml" "$vm/tmp/gitrepo-git-helm.yaml" >/dev/null
  vm_exec "$vm" kubectl apply -f /tmp/gitrepo-git-helm.yaml
  if wait_for_condition "$TIMEOUT_SEC" fleet_gitrepo_ready_check "$vm" bundle-git-helm fleet-local fleet-bundle-git-helm &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n fleet-bundle-git-helm --all --timeout=90s >/dev/null 2>&1; then
    pass_case "$suite" "bundle-git-helm-gitrepo"
  else
    dump_fleet_diag "$vm" fleet-bundle-git-helm
    fail_case "$suite" "bundle-git-helm-gitrepo" "Fleet Git Helm GitRepo bundle-git-helm did not reconcile to Ready"
  fi

  # Case 7: Fleet bundle (fleet.yaml + gitrepo.yaml) for Raw YAML workload
  local c7="$out_root/bundle-raw-yaml"
  run_gt generate --to fleet \
    --workload yaml \
    --git-repo "$git_url" \
    --git-ref main \
    --git-path raw-yaml-app \
    --name bundle-raw \
    -n fleet-bundle-raw \
    --controller-namespace fleet-local \
    --fleet-gitrepo \
    -o "$c7"
  run_gt validate "$c7"
  push_bundle_to_vm_git "$vm" "$c7" "raw-yaml-app"
  incus file push "$c7/gitrepo.yaml" "$vm/tmp/gitrepo-raw.yaml" >/dev/null
  vm_exec "$vm" kubectl apply -f /tmp/gitrepo-raw.yaml
  if wait_for_condition "$TIMEOUT_SEC" fleet_gitrepo_ready_check "$vm" bundle-raw fleet-local fleet-bundle-raw &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment/raw-demo -n fleet-bundle-raw --timeout=90s >/dev/null 2>&1 &&
     vm_exec "$vm" kubectl get configmap raw-nested-cfg -n fleet-bundle-raw >/dev/null 2>&1; then
    pass_case "$suite" "bundle-raw-yaml-gitrepo"
  else
    dump_fleet_diag "$vm" fleet-bundle-raw
    fail_case "$suite" "bundle-raw-yaml-gitrepo" "Fleet Raw YAML GitRepo bundle-raw did not reconcile to Ready"
  fi

  # Case 8: Deploy Headlamp Kubernetes Web UI via Fleet GitRepo bundle
  local c8="$out_root/bundle-headlamp"
  run_gt generate --to fleet \
    --repo https://kubernetes-sigs.github.io/headlamp/ \
    --chart headlamp \
    --version 0.46.0 \
    --name fleet-headlamp \
    -n fleet-headlamp \
    --controller-namespace fleet-local \
    --fleet-gitrepo \
    --fleet-gitrepo-url "$git_url" \
    --fleet-git-branch main \
    --fleet-bundle-path bundles/headlamp \
    --validate-values \
    --set replicaCount=1 \
    --set serviceAccount.name=fleet-headlamp \
    -o "$c8"
  run_gt validate "$c8"
  push_bundle_to_vm_git "$vm" "$c8" "bundles/headlamp"
  incus file push "$c8/gitrepo.yaml" "$vm/tmp/gitrepo-headlamp.yaml" >/dev/null
  vm_exec "$vm" kubectl apply -f /tmp/gitrepo-headlamp.yaml
  if wait_for_condition "$TIMEOUT_SEC" fleet_gitrepo_ready_check "$vm" fleet-headlamp fleet-local fleet-headlamp &&
     vm_exec "$vm" kubectl wait --for=condition=Available deployment -n fleet-headlamp --all --timeout=120s >/dev/null 2>&1; then
    pass_case "$suite" "bundle-headlamp-gitrepo"
  else
    dump_fleet_diag "$vm" fleet-headlamp
    fail_case "$suite" "bundle-headlamp-gitrepo" "Fleet Headlamp GitRepo bundle did not reconcile to Ready"
  fi
}

log "Building sextant into $BIN..."
(cd "$ROOT_DIR" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o "$BIN" ./cmd/sextant)

ensure_registry_container
ensure_base_vm_image

SUITES=()
case "$METHOD" in
  all) SUITES=(flux argocd fleet) ;;
  flux) SUITES=(flux) ;;
  argocd) SUITES=(argocd) ;;
  fleet) SUITES=(fleet) ;;
esac

for s in "${SUITES[@]}"; do
  case "$s" in
    flux) CREATED_VMS+=("k3s-flux") ;;
    argocd) CREATED_VMS+=("k3s-argocd") ;;
    fleet) CREATED_VMS+=("k3s-fleet") ;;
  esac
done

OVERALL_RC=0
if [[ "$PARALLEL" -eq 1 && "${#SUITES[@]}" -gt 1 ]]; then
  PIDS=()
  for s in "${SUITES[@]}"; do
    (
      case "$s" in
        flux) run_flux_suite ;;
        argocd) run_argocd_suite ;;
        fleet) run_fleet_suite ;;
      esac
    ) &
    PIDS+=($!)
  done
  for pid in "${PIDS[@]}"; do
    if ! wait "$pid"; then
      OVERALL_RC=1
    fi
  done
else
  for s in "${SUITES[@]}"; do
    rc=0
    (
      case "$s" in
        flux) run_flux_suite ;;
        argocd) run_argocd_suite ;;
        fleet) run_fleet_suite ;;
      esac
    ) &
    suite_pid=$!
    if ! wait "$suite_pid"; then
      rc=1
    fi
    if [[ "$rc" -ne 0 ]]; then
      OVERALL_RC=1
      if [[ "$CONTINUE_ON_ERROR" -eq 0 ]]; then
        break
      fi
    fi
    if [[ "$KEEP_VMS" -eq 0 ]]; then
      vm_name="k3s-$s"
      log "[$vm_name] Deleting ephemeral VM before next suite..."
      incus delete -f "$vm_name" >/dev/null 2>&1 || true
    fi
  done
fi

echo ""
echo "==================== E2E SUMMARY ===================="
FAIL_COUNT=0
PASS_COUNT=0
for f in "$RESULTS_DIR"/*.results; do
  [[ -e "$f" ]] || continue
  cat "$f"
  p="$(grep -c '^PASS ' "$f" || true)"
  fl="$(grep -c '^FAIL ' "$f" || true)"
  PASS_COUNT=$((PASS_COUNT + p))
  FAIL_COUNT=$((FAIL_COUNT + fl))
done
echo "====================================================="
echo "Total PASS: $PASS_COUNT | Total FAIL: $FAIL_COUNT"

if [[ "$FAIL_COUNT" -gt 0 || "$OVERALL_RC" -ne 0 ]]; then
  exit 1
fi
