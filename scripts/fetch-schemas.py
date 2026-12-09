#!/usr/bin/env python3
"""Fetch and normalize official CRD JSON schemas for offline validation."""

import copy
import json
import urllib.request
from pathlib import Path
import yaml

ROOT = Path(__file__).resolve().parent.parent
DATA_DIR = ROOT / "schemas" / "data"

DATREE_COMMIT = "784ec895547a36e548e6810b41f27baade3a0890"
DATREE_BASE = f"https://raw.githubusercontent.com/datreeio/CRDs-catalog/{DATREE_COMMIT}"
DATREE_SCHEMAS = {
    "flux_helmrelease_v2.json": f"{DATREE_BASE}/helm.toolkit.fluxcd.io/helmrelease_v2.json",
    "flux_helmrepository_v1.json": f"{DATREE_BASE}/source.toolkit.fluxcd.io/helmrepository_v1.json",
    "flux_ocirepository_v1.json": f"{DATREE_BASE}/source.toolkit.fluxcd.io/ocirepository_v1.json",
    "flux_gitrepository_v1.json": f"{DATREE_BASE}/source.toolkit.fluxcd.io/gitrepository_v1.json",
    "flux_kustomization_v1.json": f"{DATREE_BASE}/kustomize.toolkit.fluxcd.io/kustomization_v1.json",
    "argo_application_v1alpha1.json": f"{DATREE_BASE}/argoproj.io/application_v1alpha1.json",
    "argo_applicationset_v1alpha1.json": f"{DATREE_BASE}/argoproj.io/applicationset_v1alpha1.json",
}

FLEET_COMMIT = "5449d25d5ff3184220d75e21315ce8377e80c6ef"
FLEET_CRDS_URL = f"https://raw.githubusercontent.com/rancher/fleet/{FLEET_COMMIT}/charts/fleet-crd/templates/crds.yaml"


def fetch_bytes(url: str) -> bytes:
    req = urllib.request.Request(url, headers={"User-Agent": "sextant-schema-fetcher/1.0"})
    with urllib.request.urlopen(req, timeout=30) as resp:
        return resp.read()


def convert_openapi_to_jsonschema(node, key_name=None, is_root=False):
    """Recursively normalize Kubernetes OpenAPI v3 schema into Draft-07 JSON Schema."""
    if isinstance(node, list):
        return [convert_openapi_to_jsonschema(item) for item in node]
    if not isinstance(node, dict):
        return node

    out = {}
    preserve_unknown = bool(node.get("x-kubernetes-preserve-unknown-fields"))
    nullable = bool(node.get("nullable"))
    int_or_string = bool(node.get("x-kubernetes-int-or-string"))

    for k, v in node.items():
        if k.startswith("x-kubernetes-") or k in ("nullable",):
            continue
        if k == "properties" and isinstance(v, dict):
            out[k] = {pk: convert_openapi_to_jsonschema(pv, key_name=pk) for pk, pv in v.items()}
        elif k == "additionalProperties" and isinstance(v, dict):
            out[k] = convert_openapi_to_jsonschema(v)
        elif k == "items":
            out[k] = convert_openapi_to_jsonschema(v)
        elif k in ("allOf", "anyOf", "oneOf") and isinstance(v, list):
            out[k] = [convert_openapi_to_jsonschema(item) for item in v]
        else:
            out[k] = convert_openapi_to_jsonschema(v)

    if int_or_string:
        out.pop("type", None)
        out.pop("format", None)
        variants = [{"type": "integer"}, {"type": "string"}]
        if nullable:
            variants.append({"type": "null"})
        out["anyOf"] = variants
    elif nullable:
        t = out.get("type")
        if isinstance(t, str):
            out["type"] = [t, "null"]
        elif isinstance(t, list) and "null" not in t:
            out["type"] = t + ["null"]

    # Enforce strict property checking on CRD objects except open fields and k8s ObjectMeta.
    if (
        out.get("type") == "object"
        and isinstance(out.get("properties"), dict)
        and not preserve_unknown
        and "additionalProperties" not in out
        and key_name != "metadata"
    ):
        out["additionalProperties"] = False

    if is_root:
        out["$schema"] = "http://json-schema.org/draft-07/schema#"

    return out


def build_kustomization_schema() -> dict:
    return {
        "$schema": "http://json-schema.org/draft-07/schema#",
        "type": "object",
        "required": ["apiVersion", "kind", "resources"],
        "additionalProperties": True,
        "properties": {
            "apiVersion": {
                "type": "string",
                "enum": ["kustomize.config.k8s.io/v1beta1"],
            },
            "kind": {
                "type": "string",
                "enum": ["Kustomization"],
            },
            "namespace": {"type": "string"},
            "resources": {
                "type": "array",
                "items": {"type": "string"},
            },
            "commonLabels": {
                "type": "object",
                "additionalProperties": {"type": "string"},
            },
            "commonAnnotations": {
                "type": "object",
                "additionalProperties": {"type": "string"},
            },
        },
    }


def main():
    DATA_DIR.mkdir(parents=True, exist_ok=True)

    for filename, url in DATREE_SCHEMAS.items():
        print(f"Downloading {filename} ...")
        raw = fetch_bytes(url)
        parsed = json.loads(raw.decode("utf-8"))
        if "$schema" not in parsed:
            parsed["$schema"] = "http://json-schema.org/draft-07/schema#"
        (DATA_DIR / filename).write_text(json.dumps(parsed, indent=2) + "\n", encoding="utf-8")

    print("Downloading Rancher Fleet CRDs ...")
    fleet_raw = fetch_bytes(FLEET_CRDS_URL).decode("utf-8")
    crds = {}
    for doc in yaml.safe_load_all(fleet_raw):
        if not doc or not isinstance(doc, dict):
            continue
        name = doc.get("metadata", {}).get("name")
        if name in ("helmops.fleet.cattle.io", "gitrepos.fleet.cattle.io", "bundles.fleet.cattle.io"):
            crds[name] = doc

    for required_crd in ("helmops.fleet.cattle.io", "gitrepos.fleet.cattle.io", "bundles.fleet.cattle.io"):
        if required_crd not in crds:
            raise RuntimeError(f"Missing {required_crd} in Fleet CRDs YAML")

    def extract_crd_schema(crd_doc: dict) -> dict:
        versions = crd_doc["spec"]["versions"]
        for ver in versions:
            if ver.get("name") == "v1alpha1":
                return ver["schema"]["openAPIV3Schema"]
        return versions[0]["schema"]["openAPIV3Schema"]

    helmop_schema = convert_openapi_to_jsonschema(extract_crd_schema(crds["helmops.fleet.cattle.io"]), is_root=True)
    gitrepo_schema = convert_openapi_to_jsonschema(extract_crd_schema(crds["gitrepos.fleet.cattle.io"]), is_root=True)

    bundle_openapi = extract_crd_schema(crds["bundles.fleet.cattle.io"])
    bundle_spec = copy.deepcopy(bundle_openapi["properties"]["spec"])
    gitrepo_spec = copy.deepcopy(extract_crd_schema(crds["gitrepos.fleet.cattle.io"])["properties"]["spec"])

    fleet_yaml_openapi = {
        "type": "object",
        "properties": {
            "name": {"type": "string"},
            "labels": {
                "type": "object",
                "additionalProperties": {"type": "string"},
            },
            **bundle_spec["properties"],
            "targetCustomizations": copy.deepcopy(bundle_spec["properties"]["targets"]),
            "overrideTargets": copy.deepcopy(gitrepo_spec["properties"]["targets"]),
            "imageScans": {
                "type": "array",
                "items": {"type": "object", "x-kubernetes-preserve-unknown-fields": True},
            },
        },
    }
    fleet_yaml_schema = convert_openapi_to_jsonschema(fleet_yaml_openapi, is_root=True)

    (DATA_DIR / "fleet_helmop_v1alpha1.json").write_text(json.dumps(helmop_schema, indent=2) + "\n", encoding="utf-8")
    (DATA_DIR / "fleet_gitrepo_v1alpha1.json").write_text(json.dumps(gitrepo_schema, indent=2) + "\n", encoding="utf-8")
    (DATA_DIR / "fleet_fleetyaml.json").write_text(json.dumps(fleet_yaml_schema, indent=2) + "\n", encoding="utf-8")
    (DATA_DIR / "kustomization_v1beta1.json").write_text(
        json.dumps(build_kustomization_schema(), indent=2) + "\n", encoding="utf-8"
    )

    print("Successfully generated all 10 schemas in", DATA_DIR)


if __name__ == "__main__":
    main()
