package oci_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"sextant/internal/ir"
	"sextant/internal/sources/oci"
)

func makeSyntheticHelmTgz(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"podinfo/Chart.yaml":         "apiVersion: v2\nname: podinfo\nversion: 6.17.0\nappVersion: 6.17.0\n",
		"podinfo/values.yaml":        "replicaCount: 1\n",
		"podinfo/values.schema.json": `{"type":"object","properties":{"replicaCount":{"type":"integer"}}}`,
	}
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func shaDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestOCIClientListTagsAndLoadChart(t *testing.T) {
	chartBlob := makeSyntheticHelmTgz(t)
	blobDigest := shaDigest(chartBlob)
	configBytes := []byte(`{"name":"podinfo","version":"6.17.0"}`)
	configDigest := shaDigest(configBytes)

	manifestObj := ocispec.Manifest{
		MediaType: ocispec.MediaTypeImageManifest,
		Config: ocispec.Descriptor{
			MediaType: "application/vnd.cncf.helm.config.v1+json",
			Digest:    ocispec.Descriptor{}.Digest,
			Size:      int64(len(configBytes)),
		},
		Layers: []ocispec.Descriptor{{
			MediaType: "application/vnd.cncf.helm.chart.content.v1.tar+gzip",
			Size:      int64(len(chartBlob)),
		}},
	}
	manifestObj.Config.Digest = ocispec.Descriptor{Digest: manifestObj.Config.Digest}.Digest
	_ = configDigest
	// Build manifest JSON with explicit string digests.
	manifestPayload, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     ocispec.MediaTypeImageManifest,
		"config": map[string]any{
			"mediaType": "application/vnd.cncf.helm.config.v1+json",
			"digest":    configDigest,
			"size":      len(configBytes),
		},
		"layers": []map[string]any{{
			"mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip",
			"digest":    blobDigest,
			"size":      len(chartBlob),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	manifestDigest := shaDigest(manifestPayload)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.WriteHeader(http.StatusOK)
		case "/v2/team/podinfo/tags/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"team/podinfo","tags":["6.16.0","6.17.0","6.17.0.sig","sha256-abc"]}`))
		case "/v2/team/podinfo/manifests/6.17.0":
			w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
			w.Header().Set("Docker-Content-Digest", manifestDigest)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(manifestPayload)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(manifestPayload)
			}
		case "/v2/team/podinfo/blobs/" + blobDigest:
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Docker-Content-Digest", blobDigest)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(chartBlob)))
			if r.Method != http.MethodHead {
				_, _ = w.Write(chartBlob)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	parsed, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ociRef := "oci://" + parsed.Host + "/team/podinfo"

	client := oci.NewClient(true)
	tags, err := client.ListTags(context.Background(), ociRef)
	if err != nil {
		t.Fatalf("ListTags error: %v", err)
	}
	wantTags := []string{"6.17.0", "6.16.0"}
	if !reflect.DeepEqual(tags, wantTags) {
		t.Fatalf("ListTags = %v, want %v", tags, wantTags)
	}

	meta, err := client.LoadChart(context.Background(), ociRef, "")
	if err != nil {
		t.Fatalf("LoadChart error: %v", err)
	}
	if meta.Source.Kind != ir.SourceOCI || meta.Version != "6.17.0" || !meta.HasValuesSchema {
		t.Fatalf("unexpected OCI metadata: %+v", meta)
	}
	if meta.DefaultValuesYAML != "replicaCount: 1\n" {
		t.Fatalf("unexpected values: %q", meta.DefaultValuesYAML)
	}
}

func TestOCIClientRejectsTamperedLayerDigest(t *testing.T) {
	chartBlob := makeSyntheticHelmTgz(t)
	tamperedBlob := makeSyntheticHelmTgz(t)
	tamperedBlob[len(tamperedBlob)-1] ^= 0xff

	blobDigest := shaDigest(chartBlob)
	configDigest := shaDigest([]byte(`{"name":"podinfo","version":"6.17.0"}`))

	manifestPayload, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     ocispec.MediaTypeImageManifest,
		"config": map[string]any{
			"mediaType": "application/vnd.cncf.helm.config.v1+json",
			"digest":    configDigest,
			"size":      35,
		},
		"layers": []map[string]any{{
			"mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip",
			"digest":    blobDigest,
			"size":      len(chartBlob),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	manifestDigest := shaDigest(manifestPayload)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.WriteHeader(http.StatusOK)
		case "/v2/team/podinfo/tags/list":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"team/podinfo","tags":["6.17.0"]}`))
		case "/v2/team/podinfo/manifests/6.17.0":
			w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
			w.Header().Set("Docker-Content-Digest", manifestDigest)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(manifestPayload)))
			_, _ = w.Write(manifestPayload)
		case "/v2/team/podinfo/blobs/" + blobDigest:
			// Omit Docker-Content-Digest (or spoof expected header) while serving tampered bytes.
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Docker-Content-Digest", blobDigest)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(tamperedBlob)))
			_, _ = w.Write(tamperedBlob)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	parsed, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := oci.NewClient(true)
	if _, err := client.LoadChart(context.Background(), "oci://"+parsed.Host+"/team/podinfo", "6.17.0"); err == nil {
		t.Fatalf("expected LoadChart to reject layer with tampered bytes")
	}
}
