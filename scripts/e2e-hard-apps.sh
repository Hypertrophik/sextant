#!/usr/bin/env bash
set -euo pipefail

# Parallel live k3s stress test for sextant using historically hard Kubernetes apps
# translated from existing hand-written GitOps YAML across Flux v2, Argo CD, and Rancher Fleet.
#
# Apps tested concurrently across 3 parallel k3s VMs (k3s-hard-flux, k3s-hard-argocd, k3s-hard-fleet):
#   1. cert-manager (v1.21.3)         - Source: existing Argo CD Application YAML (CRDs, webhooks, v-semver, jqPathExpressions)
#   2. external-secrets (2.15.0)      - Source: existing Fleet fleet.yaml + values.yaml (CRDs, webhooks, comparePatches)
#   3. kube-prometheus-stack (94.6.0) - Source: existing Flux HelmRelease + HelmRepository (>256KB CRDs, SSA, hooks, Grafana)

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BASE_TEMPLATE_VM="k3s-base-template"
REGISTRY_CT_NAME="k3s-registry"
KEEP_VMS=0
VM_MEMORY="2560MiB"
VM_CPUS="4"
TIMEOUT_SEC=420

while [[ $# -gt 0 ]]; do
  case "$1" in
    --keep) KEEP_VMS=1; shift ;;
    --memory) VM_MEMORY="${2:-2560MiB}"; shift 2 ;;
    --timeout) TIMEOUT_SEC="${2:-420}"; shift 2 ;;
    -h|--help)
      echo "Usage: scripts/e2e-hard-apps.sh [--keep] [--memory 2560MiB] [--timeout 420]"
      exit 0
      ;;
    *) echo "Unknown flag: $1" >&2; exit 2 ;;
  esac
done

WORKDIR="$(mktemp -d /tmp/sextant-hard-e2e.XXXXXX)"
BIN="$WORKDIR/sextant"
RESULTS_DIR="$WORKDIR/results"
INPUTS_DIR="$WORKDIR/inputs"
mkdir -p "$RESULTS_DIR" "$INPUTS_DIR"

VMS=(k3s-hard-flux k3s-hard-argocd k3s-hard-fleet)

cleanup() {
  local rc=$?
  if [[ "$KEEP_VMS" -eq 0 ]]; then
    for vm in "${VMS[@]}"; do
      if incus info "$vm" >/dev/null 2>&1; then
        echo "[cleanup] Deleting ephemeral VM $vm..."
        incus delete -f "$vm" >/dev/null 2>&1 || true
      fi
    done
  else
    echo "[cleanup] --keep specified; retaining VMs: ${VMS[*]}"
  fi
  rm -rf "$WORKDIR"
  exit "$rc"
}
trap cleanup EXIT

log() {
  printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*"
}

pass_case() {
  local suite="$1" case_name="$2"
  log "PASS [$suite/$case_name]"
  printf 'PASS %s/%s\n' "$suite" "$case_name" >> "$RESULTS_DIR/$suite.results"
}

fail_case() {
  local suite="$1" case_name="$2" msg="$3"
  log "FAIL [$suite/$case_name]: $msg"
  printf 'FAIL %s/%s: %s\n' "$suite" "$case_name" "$msg" >> "$RESULTS_DIR/$suite.results"
}

vm_exec() {
  local vm="$1"; shift
  incus exec "$vm" -- "$@"
}

vm_shell() {
  local vm="$1" script="$2"
  incus exec "$vm" -- bash -euo pipefail -c "$script"
}

wait_for_condition() {
  local timeout="$1"; shift
  local start now
  start="$(date +%s)"
  while true; do
    if "$@"; then
      return 0
    fi
    now="$(date +%s)"
    if (( now - start >= timeout )); then
      return 1
    fi
    sleep 4
  done
}

bootstrap_k3s_vm() {
  local vm="$1"
  local mem="${2:-$VM_MEMORY}"
  log "[$vm] Cloning VM from '$BASE_TEMPLATE_VM' (cpu=$VM_CPUS, mem=$mem)..."
  incus delete -f "$vm" >/dev/null 2>&1 || true
  incus copy "$BASE_TEMPLATE_VM" "$vm" >/dev/null
  incus config set "$vm" limits.cpu="$VM_CPUS" limits.memory="$mem" >/dev/null
  incus start "$vm" >/dev/null

  wait_for_condition 120 vm_exec "$vm" true >/dev/null 2>&1

  local vm_ip=""
  for _ in $(seq 1 30); do
    vm_ip="$(incus list "$vm" -f csv -c 4 | awk -F' ' '{print $1}' | head -n1 || true)"
    [[ -n "$vm_ip" ]] && break
    sleep 2
  done
  [[ -n "$vm_ip" ]] || { echo "[$vm] Failed to obtain IPv4" >&2; return 1; }

  vm_shell "$vm" "
    if ! grep -q '1.1.1.1' /etc/resolv.conf 2>/dev/null; then
      rm -f /etc/resolv.conf
      printf 'nameserver 1.1.1.1\nnameserver 8.8.8.8\n' > /etc/resolv.conf
    fi
    systemctl start k3s >/dev/null 2>&1 || true
    systemctl start git-http-server >/dev/null 2>&1 || true
    for i in \$(seq 1 60); do
      kubectl get nodes 2>/dev/null | grep -q ' Ready ' && break
      sleep 2
    done
    for i in \$(seq 1 60); do
      kubectl get pods -n kube-system -l k8s-app=kube-dns --no-headers 2>/dev/null | grep -q 'Running' && break
      sleep 2
    done
    kubectl wait --for=condition=Ready pods -n kube-system -l k8s-app=kube-dns --timeout=120s >/dev/null
  "
  echo "$vm_ip" > "$WORKDIR/$vm.ip"
  log "[$vm] Ready (IPv4=$vm_ip)"
}

kubectl_apply_dir() {
  local vm="$1" local_dir="$2"
  local remote_dir="/tmp/e2e-apply/$(basename "$local_dir")-$$-$RANDOM"
  vm_exec "$vm" mkdir -p "$remote_dir"
  for f in "$local_dir"/*.yaml; do
    [[ -e "$f" ]] || continue
    incus file push "$f" "$vm$remote_dir/$(basename "$f")" >/dev/null
  done
  if [[ -f "$local_dir/namespace.yaml" ]]; then
    vm_exec "$vm" kubectl apply -f "$remote_dir/namespace.yaml" >/dev/null
  fi
  for f in "$local_dir"/*.yaml; do
    [[ -e "$f" ]] || continue
    local base; base="$(basename "$f")"
    [[ "$base" == "namespace.yaml" || "$base" == "kustomization.yaml" ]] && continue
    vm_exec "$vm" kubectl apply -f "$remote_dir/$base" >/dev/null
  done
}

push_bundle_to_vm_git() {
  local vm="$1" local_dir="$2" repo_subdir="$3"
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

verify_cert_manager_functional() {
  local vm="$1"
  vm_shell "$vm" '
    kubectl wait --for=condition=Established crd/certificates.cert-manager.io crd/issuers.cert-manager.io --timeout=90s >/dev/null
    kubectl wait --for=condition=Available deployment/cert-manager deployment/cert-manager-cainjector deployment/cert-manager-webhook -n cert-manager --timeout=180s >/dev/null
    cat <<EOF | kubectl apply -f - >/dev/null
apiVersion: cert-manager.io/v1
kind: Issuer
metadata:
  name: e2e-selfsigned
  namespace: cert-manager
spec:
  selfSigned: {}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: e2e-smoke-cert
  namespace: cert-manager
spec:
  secretName: e2e-smoke-tls
  dnsNames:
    - smoke.example.local
  issuerRef:
    name: e2e-selfsigned
    kind: Issuer
EOF
    kubectl wait --for=condition=Ready certificate/e2e-smoke-cert -n cert-manager --timeout=120s >/dev/null
  '
}

verify_external_secrets_functional() {
  local vm="$1"
  vm_shell "$vm" '
    kubectl wait --for=condition=Established crd/externalsecrets.external-secrets.io crd/secretstores.external-secrets.io --timeout=90s >/dev/null
    kubectl wait --for=condition=Available deployment -n external-secrets --all --timeout=180s >/dev/null
  '
}

verify_kps_functional() {
  local vm="$1"
  vm_shell "$vm" '
    kubectl wait --for=condition=Established crd/prometheuses.monitoring.coreos.com crd/servicemonitors.monitoring.coreos.com --timeout=120s >/dev/null
    kubectl wait --for=condition=Available deployment -n monitoring --all --timeout=240s >/dev/null
  '
}

flux_hr_ready() {
  local vm="$1" name="$2"
  local s
  s="$(vm_exec "$vm" kubectl get helmrelease "$name" -n flux-system -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  [[ "$s" == "True" ]]
}

argo_app_ready() {
  local vm="$1" name="$2"
  local sync health
  sync="$(vm_exec "$vm" kubectl get application "$name" -n argocd -o jsonpath='{.status.sync.status}' 2>/dev/null || true)"
  health="$(vm_exec "$vm" kubectl get application "$name" -n argocd -o jsonpath='{.status.health.status}' 2>/dev/null || true)"
  [[ "$sync" == "Synced" && "$health" == "Healthy" ]]
}

fleet_helmop_ready() {
  local vm="$1" name="$2"
  local s
  s="$(vm_exec "$vm" kubectl get helmop "$name" -n fleet-local -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  [[ "$s" == "True" ]]
}

fleet_gitrepo_ready() {
  local vm="$1" name="$2"
  local s
  s="$(vm_exec "$vm" kubectl get gitrepo "$name" -n fleet-local -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  [[ "$s" == "True" ]]
}

# ==============================================================================
# Prepare existing hand-written GitOps YAML inputs (one per source format!)
# ==============================================================================
prepare_inputs() {
  # 1. Existing Argo CD Application YAML for cert-manager
  mkdir -p "$INPUTS_DIR/argo-cert-manager"
  cat <<'EOF' > "$INPUTS_DIR/argo-cert-manager/application.yaml"
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: cert-manager
  namespace: argocd
  finalizers:
    - resources-finalizer.argocd.argoproj.io
spec:
  project: default
  source:
    repoURL: https://charts.jetstack.io
    chart: cert-manager
    targetRevision: v1.21.3
    helm:
      releaseName: cert-manager
      values: |
        crds:
          enabled: true
        replicaCount: 1
        webhook:
          replicaCount: 1
        cainjector:
          replicaCount: 1
      parameters:
        - name: prometheus.enabled
          value: "false"
  destination:
    server: https://kubernetes.default.svc
    namespace: cert-manager
  ignoreDifferences:
    - group: admissionregistration.k8s.io
      kind: ValidatingWebhookConfiguration
      jqPathExpressions:
        - .webhooks[].clientConfig.caBundle
  syncPolicy:
    automated:
      enabled: true
      prune: true
      selfHeal: true
    syncOptions:
      - CreateNamespace=true
      - ServerSideApply=true
      - Replace=true
    retry:
      limit: 5
EOF

  # 2. Existing Fleet bundle (fleet.yaml + sibling values.yaml) for external-secrets
  mkdir -p "$INPUTS_DIR/fleet-external-secrets"
  cat <<'EOF' > "$INPUTS_DIR/fleet-external-secrets/values.yaml"
installCRDs: true
replicaCount: 1
webhook:
  port: 9443
certController:
  requeueInterval: 5m
EOF
  cat <<'EOF' > "$INPUTS_DIR/fleet-external-secrets/fleet.yaml"
name: external-secrets
defaultNamespace: external-secrets
createNamespace: true
helm:
  releaseName: external-secrets
  repo: https://charts.external-secrets.io
  chart: external-secrets
  version: 2.15.0
  valuesFiles:
    - values.yaml
  timeoutSeconds: 300
correctDrift:
  enabled: true
diff:
  comparePatches:
    - apiVersion: admissionregistration.k8s.io/v1
      kind: ValidatingWebhookConfiguration
      name: secretstore-validate
      jsonPointers:
        - /webhooks/0/clientConfig/caBundle
EOF

  # 3. Existing Flux v2 HelmRepository + HelmRelease for kube-prometheus-stack (>256KB CRDs!)
  mkdir -p "$INPUTS_DIR/flux-kps"
  cat <<'EOF' > "$INPUTS_DIR/flux-kps/helmrepository.yaml"
apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata:
  name: prometheus-community
  namespace: flux-system
spec:
  interval: 1h
  url: https://prometheus-community.github.io/helm-charts
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: kube-prometheus-stack
  namespace: flux-system
spec:
  interval: 15m
  timeout: 10m
  releaseName: kube-prometheus-stack
  targetNamespace: monitoring
  chart:
    spec:
      chart: kube-prometheus-stack
      version: 94.6.0
      sourceRef:
        kind: HelmRepository
        name: prometheus-community
        namespace: flux-system
  install:
    createNamespace: true
    crds: CreateReplace
    serverSideApply: true
    remediation:
      retries: 3
  upgrade:
    crds: CreateReplace
    serverSideApply: enabled
    remediation:
      retries: 3
  driftDetection:
    mode: enabled
  values:
    defaultRules:
      create: false
    alertmanager:
      enabled: false
    prometheus:
      enabled: false
    nodeExporter:
      enabled: false
    kubeStateMetrics:
      enabled: false
    kubeApiServer:
      enabled: false
    kubelet:
      enabled: false
    kubeControllerManager:
      enabled: false
    coreDns:
      enabled: false
    kubeDns:
      enabled: false
    kubeEtcd:
      enabled: false
    kubeScheduler:
      enabled: false
    kubeProxy:
      enabled: false
    grafana:
      enabled: true
      replicas: 1
      defaultDashboardsEnabled: false
      sidecar:
        dashboards:
          enabled: false
        datasources:
          enabled: false
    prometheusOperator:
      enabled: true
      admissionWebhooks:
        enabled: true
      tls:
        enabled: true
EOF
}

# ==============================================================================
# Suite 1: Flux v2 (runs concurrently with Argo CD and Fleet suites)
# ==============================================================================
run_flux_hard_suite() {
  local vm="k3s-hard-flux" suite="flux"
  : > "$RESULTS_DIR/$suite.results"
  bootstrap_k3s_vm "$vm"
  log "[$vm] Installing Flux v2..."
  vm_shell "$vm" '
    kubectl apply --server-side -f /opt/e2e-cache/flux-install.yaml >/dev/null
    kubectl wait --for=condition=Available deployment -n flux-system --all --timeout=240s >/dev/null
  '

  local out="$WORKDIR/out/$suite"
  mkdir -p "$out"

  # Translate Argo cert-manager -> Flux
  "$BIN" convert --from "$INPUTS_DIR/argo-cert-manager" --to flux -o "$out/cert-manager" >/dev/null
  "$BIN" validate "$out/cert-manager" >/dev/null
  # Translate Fleet external-secrets -> Flux
  "$BIN" convert --from "$INPUTS_DIR/fleet-external-secrets" --to flux -o "$out/external-secrets" >/dev/null
  "$BIN" validate "$out/external-secrets" >/dev/null
  # Native Flux kube-prometheus-stack
  cp -r "$INPUTS_DIR/flux-kps" "$out/kps"
  "$BIN" validate "$out/kps" >/dev/null

  # Apply all 3 apps concurrently to Flux!
  log "[$vm] Applying cert-manager (from Argo), external-secrets (from Fleet), and kube-prometheus-stack (native Flux) in parallel..."
  kubectl_apply_dir "$vm" "$out/cert-manager"
  kubectl_apply_dir "$vm" "$out/external-secrets"
  kubectl_apply_dir "$vm" "$out/kps"

  if wait_for_condition "$TIMEOUT_SEC" flux_hr_ready "$vm" cert-manager && verify_cert_manager_functional "$vm"; then
    pass_case "$suite" "cert-manager-from-argo"
  else
    vm_exec "$vm" kubectl get hr,pods -A >&2 || true
    fail_case "$suite" "cert-manager-from-argo" "cert-manager failed to reconcile or issue smoke certificate"
  fi

  if wait_for_condition "$TIMEOUT_SEC" flux_hr_ready "$vm" external-secrets && verify_external_secrets_functional "$vm"; then
    pass_case "$suite" "external-secrets-from-fleet"
  else
    vm_exec "$vm" kubectl get hr,pods -A >&2 || true
    fail_case "$suite" "external-secrets-from-fleet" "external-secrets failed to reconcile"
  fi

  if wait_for_condition "$TIMEOUT_SEC" flux_hr_ready "$vm" kube-prometheus-stack && verify_kps_functional "$vm"; then
    pass_case "$suite" "kube-prometheus-stack-native"
  else
    vm_exec "$vm" kubectl get hr,pods -A >&2 || true
    fail_case "$suite" "kube-prometheus-stack-native" "kube-prometheus-stack failed to reconcile"
  fi
}

# ==============================================================================
# Suite 2: Argo CD (runs concurrently with Flux and Fleet suites)
# ==============================================================================
run_argocd_hard_suite() {
  local vm="k3s-hard-argocd" suite="argocd"
  : > "$RESULTS_DIR/$suite.results"
  bootstrap_k3s_vm "$vm" "4GiB"
  log "[$vm] Installing Argo CD..."
  vm_shell "$vm" '
    kubectl create namespace argocd --dry-run=client -o yaml | kubectl apply -f - >/dev/null
    kubectl apply -n argocd --server-side -f /opt/e2e-cache/argocd-install.yaml >/dev/null
    kubectl wait --for=condition=Available deployment -n argocd --all --timeout=300s >/dev/null
  '

  local out="$WORKDIR/out/$suite"
  mkdir -p "$out"

  # Native Argo cert-manager
  cp -r "$INPUTS_DIR/argo-cert-manager" "$out/cert-manager"
  "$BIN" validate "$out/cert-manager" >/dev/null
  # Translate Fleet external-secrets -> Argo CD
  "$BIN" convert --from "$INPUTS_DIR/fleet-external-secrets" --to argocd -o "$out/external-secrets" >/dev/null
  "$BIN" validate "$out/external-secrets" >/dev/null
  # Translate Flux kube-prometheus-stack -> Argo CD (tests ServerSideApply=true + Replace=true for >256KB CRDs!)
  "$BIN" convert --from "$INPUTS_DIR/flux-kps" --to argocd -o "$out/kps" >/dev/null
  "$BIN" validate "$out/kps" >/dev/null

  log "[$vm] Applying cert-manager (native Argo), external-secrets (from Fleet), and kube-prometheus-stack (from Flux) in parallel..."
  kubectl_apply_dir "$vm" "$out/cert-manager"
  kubectl_apply_dir "$vm" "$out/external-secrets"
  kubectl_apply_dir "$vm" "$out/kps"

  if wait_for_condition "$TIMEOUT_SEC" argo_app_ready "$vm" cert-manager && verify_cert_manager_functional "$vm"; then
    pass_case "$suite" "cert-manager-native"
  else
    vm_exec "$vm" kubectl get applications -n argocd -o wide >&2 || true
    fail_case "$suite" "cert-manager-native" "cert-manager failed to sync or issue smoke certificate"
  fi

  if wait_for_condition "$TIMEOUT_SEC" argo_app_ready "$vm" external-secrets && verify_external_secrets_functional "$vm"; then
    pass_case "$suite" "external-secrets-from-fleet"
  else
    vm_exec "$vm" kubectl get applications -n argocd -o wide >&2 || true
    fail_case "$suite" "external-secrets-from-fleet" "external-secrets failed to sync"
  fi

  if wait_for_condition "$TIMEOUT_SEC" argo_app_ready "$vm" kube-prometheus-stack && verify_kps_functional "$vm"; then
    pass_case "$suite" "kube-prometheus-stack-from-flux"
  else
    vm_exec "$vm" kubectl get applications -n argocd -o wide >&2 || true
    vm_exec "$vm" kubectl describe application kube-prometheus-stack -n argocd | tail -n 40 >&2 || true
    fail_case "$suite" "kube-prometheus-stack-from-flux" "kube-prometheus-stack failed to sync"
  fi
}

# ==============================================================================
# Suite 3: Rancher Fleet (runs concurrently with Flux and Argo CD suites)
# ==============================================================================
run_fleet_hard_suite() {
  local vm="k3s-hard-fleet" suite="fleet"
  : > "$RESULTS_DIR/$suite.results"
  bootstrap_k3s_vm "$vm"
  local vm_ip
  vm_ip="$(cat "$WORKDIR/$vm.ip")"
  local git_url="http://${vm_ip}:30080/git/test-workloads.git"

  log "[$vm] Installing Rancher Fleet..."
  vm_shell "$vm" '
    KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm upgrade --install --create-namespace -n cattle-fleet-system fleet-crd /opt/e2e-cache/fleet-crd.tgz --wait >/dev/null
    KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm upgrade --install --create-namespace -n cattle-fleet-system fleet /opt/e2e-cache/fleet.tgz --wait >/dev/null
    kubectl wait --for=condition=Available deployment/fleet-controller deployment/gitjob deployment/helmops -n cattle-fleet-system --timeout=240s >/dev/null
    for i in $(seq 1 60); do
      kubectl get clusters.fleet.cattle.io -n fleet-local local -o jsonpath="{.status.conditions[?(@.type==\"Ready\")].status}" 2>/dev/null | grep -q "True" && break
      sleep 3
    done
  '

  local out="$WORKDIR/out/$suite"
  mkdir -p "$out"

  # Translate Argo cert-manager -> Fleet HelmOp
  "$BIN" convert --from "$INPUTS_DIR/argo-cert-manager" --to fleet-helmop \
    --controller-namespace fleet-local --fleet-target all -o "$out/cert-manager" >/dev/null
  "$BIN" validate "$out/cert-manager" >/dev/null

  # Native Fleet external-secrets bundle via GitRepo
  mkdir -p "$out/external-secrets"
  cp "$INPUTS_DIR/fleet-external-secrets/fleet.yaml" "$INPUTS_DIR/fleet-external-secrets/values.yaml" "$out/external-secrets/"
  cat <<EOF > "$out/external-secrets/gitrepo.yaml"
apiVersion: fleet.cattle.io/v1alpha1
kind: GitRepo
metadata:
  name: external-secrets
  namespace: fleet-local
spec:
  repo: $git_url
  branch: main
  paths:
    - bundles/external-secrets
EOF
  "$BIN" validate "$out/external-secrets" >/dev/null
  push_bundle_to_vm_git "$vm" "$out/external-secrets" "bundles/external-secrets"

  # Translate Flux kube-prometheus-stack -> Fleet HelmOp
  "$BIN" convert --from "$INPUTS_DIR/flux-kps" --to fleet-helmop \
    --controller-namespace fleet-local --fleet-target all -o "$out/kps" >/dev/null
  "$BIN" validate "$out/kps" >/dev/null

  log "[$vm] Applying cert-manager (from Argo -> HelmOp), external-secrets (native Fleet GitRepo), and kube-prometheus-stack (from Flux -> HelmOp) in parallel..."
  kubectl_apply_dir "$vm" "$out/cert-manager"
  incus file push "$out/external-secrets/gitrepo.yaml" "$vm/tmp/gitrepo-eso.yaml" >/dev/null
  vm_exec "$vm" kubectl apply -f /tmp/gitrepo-eso.yaml >/dev/null
  kubectl_apply_dir "$vm" "$out/kps"

  if wait_for_condition "$TIMEOUT_SEC" fleet_helmop_ready "$vm" cert-manager && verify_cert_manager_functional "$vm"; then
    pass_case "$suite" "cert-manager-from-argo"
  else
    vm_exec "$vm" kubectl get helmop,gitrepo,bundles,bundledeployments -A >&2 || true
    fail_case "$suite" "cert-manager-from-argo" "cert-manager HelmOp failed to reconcile or issue smoke certificate"
  fi

  if wait_for_condition "$TIMEOUT_SEC" fleet_gitrepo_ready "$vm" external-secrets && verify_external_secrets_functional "$vm"; then
    pass_case "$suite" "external-secrets-native"
  else
    vm_exec "$vm" kubectl get helmop,gitrepo,bundles,bundledeployments -A >&2 || true
    fail_case "$suite" "external-secrets-native" "external-secrets GitRepo bundle failed to reconcile"
  fi

  if wait_for_condition "$TIMEOUT_SEC" fleet_helmop_ready "$vm" kube-prometheus-stack && verify_kps_functional "$vm"; then
    pass_case "$suite" "kube-prometheus-stack-from-flux"
  else
    vm_exec "$vm" kubectl get helmop,gitrepo,bundles,bundledeployments -A >&2 || true
    fail_case "$suite" "kube-prometheus-stack-from-flux" "kube-prometheus-stack HelmOp failed to reconcile"
  fi
}

# ==============================================================================
# Main: build sextant, verify infra, run all 3 suites in parallel!
# ==============================================================================
log "Building sextant into $BIN..."
(cd "$ROOT_DIR" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o "$BIN" ./cmd/sextant)

incus info "$BASE_TEMPLATE_VM" >/dev/null 2>&1 || { echo "Missing $BASE_TEMPLATE_VM; run scripts/e2e-k3s.sh first." >&2; exit 1; }
incus info "$REGISTRY_CT_NAME" >/dev/null 2>&1 || { echo "Missing $REGISTRY_CT_NAME; run scripts/e2e-k3s.sh first." >&2; exit 1; }

prepare_inputs

log "Launching Flux v2, Argo CD, and Rancher Fleet hard-app suites IN PARALLEL..."
PIDS=()
run_flux_hard_suite & PIDS+=($!)
run_argocd_hard_suite & PIDS+=($!)
run_fleet_hard_suite & PIDS+=($!)

OVERALL_RC=0
for pid in "${PIDS[@]}"; do
  if ! wait "$pid"; then
    OVERALL_RC=1
  fi
done

echo ""
echo "================ HARD-APPS PARALLEL E2E SUMMARY ================"
PASS_COUNT=0
FAIL_COUNT=0
for f in "$RESULTS_DIR"/*.results; do
  [[ -e "$f" ]] || continue
  cat "$f"
  p="$(grep -c '^PASS ' "$f" || true)"
  fl="$(grep -c '^FAIL ' "$f" || true)"
  PASS_COUNT=$((PASS_COUNT + p))
  FAIL_COUNT=$((FAIL_COUNT + fl))
done
echo "================================================================"
echo "Total PASS: $PASS_COUNT | Total FAIL: $FAIL_COUNT"

if [[ "$FAIL_COUNT" -gt 0 || "$OVERALL_RC" -ne 0 ]]; then
  exit 1
fi
