package artifacthub_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"sextant/internal/ir"
	"sextant/internal/sources/artifacthub"
	"sextant/internal/sources/cache"
)

func TestArtifactHubSearchAndCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/api/v1/packages/search" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("kind") != "0" || q.Get("ts_query_web") != "podinfo" || q.Get("official") != "true" {
			t.Errorf("unexpected search query: %v", q)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Pagination-Total-Count", "42")
		_, _ = w.Write([]byte(`{
			"packages": [{
				"package_id": "pid-1",
				"name": "podinfo",
				"normalized_name": "podinfo",
				"version": "6.17.0",
				"app_version": "6.17.0",
				"description": "Podinfo chart",
				"stars": 150,
				"has_values_schema": true,
				"repository": {
					"name": "podinfo",
					"display_name": "podinfo",
					"url": "https://stefanprodan.github.io/podinfo",
					"official": true
				}
			}]
		}`))
	}))
	defer srv.Close()

	client := artifacthub.NewClient(
		artifacthub.WithBaseURL(srv.URL),
		artifacthub.WithCache(cache.New(time.Minute, "")),
	)

	res, err := client.Search(context.Background(), artifacthub.SearchOptions{
		Query:    "podinfo",
		Official: true,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("Search error: %v", err)
	}
	if res.Total != 42 || len(res.Packages) != 1 || res.Packages[0].Version != "6.17.0" {
		t.Fatalf("unexpected search result: %+v", res)
	}

	// Second identical search should hit memory cache without calling HTTP server.
	res2, err := client.Search(context.Background(), artifacthub.SearchOptions{
		Query:    "podinfo",
		Official: true,
		Limit:    10,
	})
	if err != nil || res2.Total != 42 {
		t.Fatalf("cached search failed: %v %+v", err, res2)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP hit with caching, got %d", hits.Load())
	}
}

func TestArtifactHubLoadFullChartHTTPAndOCI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/packages/helm/grafana-community/grafana":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"package_id": "graf-id",
				"name": "grafana",
				"normalized_name": "grafana",
				"version": "14.5.0",
				"app_version": "11.0.0",
				"has_values_schema": true,
				"available_versions": [{"version": "14.5.0", "ts": 1700000000}],
				"repository": {
					"name": "grafana-community",
					"url": "https://grafana-community.github.io/helm-charts"
				}
			}`))
		case "/api/v1/packages/graf-id/14.5.0/values":
			w.Header().Set("Content-Type", "application/yaml")
			_, _ = w.Write([]byte("replicas: 1\n"))
		case "/api/v1/packages/graf-id/14.5.0/values-schema":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"type":"object","properties":{"replicas":{"type":"integer"}}}`))
		case "/api/v1/packages/helm/bitnami/nginx":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"package_id": "bit-nginx",
				"name": "nginx",
				"normalized_name": "nginx",
				"version": "25.2.16",
				"content_url": "oci://registry-1.docker.io/bitnamicharts/nginx:25.2.16",
				"has_values_schema": false,
				"repository": {
					"name": "bitnami",
					"url": "https://charts.bitnami.com/bitnami"
				}
			}`))
		case "/api/v1/packages/bit-nginx/25.2.16/values":
			// Simulate Artifact Hub SPA HTML fallback.
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!DOCTYPE html><html></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := artifacthub.NewClient(
		artifacthub.WithBaseURL(srv.URL),
		artifacthub.WithCache(nil),
	)

	graf, err := client.LoadFullChart(context.Background(), "grafana-community", "grafana", "")
	if err != nil {
		t.Fatalf("LoadFullChart grafana error: %v", err)
	}
	if graf.Source.Kind != ir.SourceHelmRepo || graf.Source.RepoURL != "https://grafana-community.github.io/helm-charts" {
		t.Fatalf("unexpected grafana source: %+v", graf.Source)
	}
	if graf.DefaultValuesYAML != "replicas: 1\n" || graf.ValuesSchemaJSON == "" {
		t.Fatalf("expected values and schema, got values=%q schema=%q", graf.DefaultValuesYAML, graf.ValuesSchemaJSON)
	}

	nginx, err := client.LoadFullChart(context.Background(), "bitnami", "nginx", "")
	if err != nil {
		t.Fatalf("LoadFullChart bitnami/nginx error: %v", err)
	}
	if nginx.Source.Kind != ir.SourceOCI || nginx.Source.FullOCIURL() != "oci://registry-1.docker.io/bitnamicharts/nginx" {
		t.Fatalf("expected OCI source from content_url, got %+v", nginx.Source)
	}
	if nginx.DefaultValuesYAML != "" {
		t.Fatalf("expected empty values when server returns HTML fallback, got %q", nginx.DefaultValuesYAML)
	}
}
