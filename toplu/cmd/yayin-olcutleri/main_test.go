package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/skylab-kulubu/skylab-infra/toplu/olcut"
)

// Issue'ya yalnız zamanlanmış koşu, o da değişken açıkken yazar. Özet her koşuda yazılır.
func TestIssueYalnizZamanlanmisVeAcikken(t *testing.T) {
	for _, x := range []struct {
		olay, acik string
		yazim      int
	}{
		{"schedule", "true", 1}, {"schedule", "", 0}, {"schedule", "false", 0}, {"workflow_dispatch", "true", 0}, {"workflow_dispatch", "", 0},
	} {
		yazim := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte("[]"))
				return
			}
			yazim++
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("{}"))
		}))
		ozet := filepath.Join(t.TempDir(), "ozet.md")
		t.Setenv("GITHUB_STEP_SUMMARY", ozet)
		t.Setenv("GITHUB_EVENT_NAME", x.olay)
		t.Setenv("OLCUT_ACIK", x.acik)
		i := olcut.Yeni("belirtec")
		i.Taban = srv.URL
		err := calistir(context.Background(), i, time.Now())
		srv.Close()
		b, _ := os.ReadFile(ozet)
		if err != nil || yazim != x.yazim || !strings.Contains(string(b), "ölçüm yok") {
			t.Errorf("%s/%q: %d yazım, %v, özet %d bayt", x.olay, x.acik, yazim, err, len(b))
		}
	}
}
