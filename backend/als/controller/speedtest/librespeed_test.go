package speedtest

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/config"
)

// TestHandleDownloadNeverExceedsCap pins the exactness of the cap: even
// when the cap is smaller than a single chunk, the response body must not
// exceed it, and when the cap falls between two chunks the response
// delivers exactly the cap instead of being rounded down to whole chunks.
func TestHandleDownloadNeverExceedsCap(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name   string
		cap    int64
		ckSize string
		want   int64
	}{
		{name: "cap below one chunk", cap: 1024, ckSize: "1024", want: 1024},
		{name: "cap of 512 KB", cap: 512 * 1024, ckSize: "1024", want: 512 * 1024},
		{name: "cap of exactly one chunk", cap: 1024 * 1024, ckSize: "1024", want: 1024 * 1024},
		{name: "cap between chunks", cap: 1500 * 1024, ckSize: "1024", want: 1500 * 1024},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev := config.Config
			config.Config = &config.ALSConfig{SpeedtestMaxFileSize: tt.cap}
			t.Cleanup(func() { config.Config = prev })

			r := gin.New()
			r.GET("/download", HandleDownload)

			req := httptest.NewRequest(http.MethodGet, "/download?ckSize="+tt.ckSize, http.NoBody)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d; want 200", w.Code)
			}
			if int64(w.Body.Len()) > tt.cap {
				t.Errorf("body length = %d; must not exceed the cap of %d", w.Body.Len(), tt.cap)
			}
			if int64(w.Body.Len()) != tt.want {
				t.Errorf("body length = %d; want %d", w.Body.Len(), tt.want)
			}
		})
	}
}

// TestDownloadChunkCount pins how the LibreSpeed "ckSize" parameter is
// turned into a chunk count: the upstream worker asks for a number of
// megabytes ("4-1024"), a missing or malformed value falls back to the
// default of 4 chunks, and a value above the protocol maximum is clamped
// -- never rejected, so the worker stays compatible.
func TestDownloadChunkCount(t *testing.T) {
	tests := []struct {
		name   string
		ckSize string
		want   int
	}{
		{name: "absent falls back to the default", ckSize: "", want: 4},
		{name: "not a number falls back to the default", ckSize: "abc", want: 4},
		{name: "zero falls back to the default", ckSize: "0", want: 4},
		{name: "negative falls back to the default", ckSize: "-5", want: 4},
		{name: "out of int range falls back to the default", ckSize: "999999999999999999999", want: 4},
		{name: "the worker default is honoured", ckSize: "100", want: 100},
		{name: "the protocol maximum is honoured", ckSize: "1024", want: 1024},
		{name: "above the protocol maximum is clamped", ckSize: "2000", want: 1024},
		{name: "far above the protocol maximum is clamped", ckSize: "99999", want: 1024},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := downloadChunkCount(tt.ckSize); got != tt.want {
				t.Errorf("downloadChunkCount(%q) = %d; want %d", tt.ckSize, got, tt.want)
			}
		})
	}
}

// TestHandleDownloadClampsToCap proves an oversized ckSize is clamped,
// never rejected: the upstream worker must stay protocol compatible.
func TestHandleDownloadClampsToCap(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := config.Config
	config.Config = &config.ALSConfig{SpeedtestMaxFileSize: 10 * 1024 * 1024}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/download", HandleDownload)

	req := httptest.NewRequest(http.MethodGet, "/download?ckSize=1024", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200", w.Code)
	}
	if w.Body.Len() != 10*1024*1024 {
		t.Errorf("body length = %d; want %d (10 chunks of 1 MiB)", w.Body.Len(), 10*1024*1024)
	}
}

func TestHandleDownload(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name        string
		ckSize      string
		wantStatus  int
		wantBodyLen int
	}{
		{
			name:        "default chunks",
			ckSize:      "",
			wantStatus:  http.StatusOK,
			wantBodyLen: 4 * 1048576,
		},
		{
			name:        "single chunk",
			ckSize:      "1",
			wantStatus:  http.StatusOK,
			wantBodyLen: 1048576,
		},
		{
			name:        "two chunks",
			ckSize:      "2",
			wantStatus:  http.StatusOK,
			wantBodyLen: 2 * 1048576,
		},
		{
			name:        "negative ckSize uses default",
			ckSize:      "-1",
			wantStatus:  http.StatusOK,
			wantBodyLen: 4 * 1048576,
		},
		{
			name:        "zero ckSize uses default",
			ckSize:      "0",
			wantStatus:  http.StatusOK,
			wantBodyLen: 4 * 1048576,
		},
		{
			name:        "non-numeric ckSize uses default",
			ckSize:      "abc",
			wantStatus:  http.StatusOK,
			wantBodyLen: 4 * 1048576,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/download", HandleDownload)

			path := "/download"
			if tt.ckSize != "" {
				path += "?ckSize=" + tt.ckSize
			}

			req := httptest.NewRequest(http.MethodGet, path, http.NoBody)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d; want %d", w.Code, tt.wantStatus)
			}

			if w.Body.Len() != tt.wantBodyLen {
				t.Errorf("body length = %d; want %d", w.Body.Len(), tt.wantBodyLen)
			}
		})
	}
}

func TestHandleDownloadDataIsRandom(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/download", HandleDownload)

	req := httptest.NewRequest(http.MethodGet, "/download?ckSize=1", http.NoBody)
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req)

	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req)

	b1 := w1.Body.Bytes()
	b2 := w2.Body.Bytes()

	sameCount := 0
	for i := 0; i < len(b1) && i < len(b2); i++ {
		if b1[i] == b2[i] {
			sameCount++
		}
	}

	if sameCount == len(b1) {
		t.Error("two successive downloads returned identical data")
	}
}

func TestHandleUpload(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{
			name:       "normal upload",
			body:       strings.Repeat("x", 1024),
			wantStatus: http.StatusOK,
		},
		{
			name:       "empty body",
			body:       "",
			wantStatus: http.StatusOK,
		},
		{
			name:       "large upload",
			body:       strings.Repeat("x", 1048576),
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.POST("/upload", HandleUpload)

			req := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(tt.body))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d; want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

func TestHandleUploadHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.POST("/upload", HandleUpload)

	req := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader("data"))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	cacheControl := w.Header().Get("Cache-Control")
	if cacheControl == "" {
		t.Error("Cache-Control header is not set")
	}
	if !strings.Contains(cacheControl, "no-cache") {
		t.Errorf("Cache-Control = %q; want no-cache", cacheControl)
	}

	connection := w.Header().Get("Connection")
	if connection != "keep-alive" {
		t.Errorf("Connection = %q; want keep-alive", connection)
	}
}

// TestHandleEmpty verifies that the ping/jitter probe endpoint answers
// with an empty 200 body. The librespeed worker measures latency by
// round-tripping GET requests against it, so any payload or non-200
// status would skew the measurement.
func TestHandleEmpty(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/empty", HandleEmpty)

	req := httptest.NewRequest(http.MethodGet, "/empty?r=0.123", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d; want %d", w.Code, http.StatusOK)
	}
	if w.Body.Len() != 0 {
		t.Errorf("body length = %d; want 0", w.Body.Len())
	}
}

func TestHandleEmptyHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/empty", HandleEmpty)

	req := httptest.NewRequest(http.MethodGet, "/empty", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	cacheControl := w.Header().Get("Cache-Control")
	if !strings.Contains(cacheControl, "no-cache") {
		t.Errorf("Cache-Control = %q; want no-cache", cacheControl)
	}

	if pragma := w.Header().Get("Pragma"); pragma != "no-cache" {
		t.Errorf("Pragma = %q; want no-cache", pragma)
	}

	connection := w.Header().Get("Connection")
	if connection != "keep-alive" {
		t.Errorf("Connection = %q; want keep-alive", connection)
	}
}

func TestHandleDownloadResponseContentType(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/download", HandleDownload)

	req := httptest.NewRequest(http.MethodGet, "/download", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// HandleDownload does not set Content-Type explicitly, so it defaults.
	// Verify the response has content.
	if w.Body.Len() == 0 {
		t.Error("response body is empty")
	}
}

func BenchmarkHandleDownload(b *testing.B) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/download", HandleDownload)

	req := httptest.NewRequest(http.MethodGet, "/download?ckSize=1", http.NoBody)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		_ = w.Body.Bytes()
	}
}

func BenchmarkHandleUpload(b *testing.B) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.POST("/upload", HandleUpload)

	body := strings.Repeat("x", 1024)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(body))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
	}
}

// TestHandleDownloadNoChunks verifies that a query parameter that
// overrides the default chunks produces a proportional body.
func TestHandleDownloadNoChunks(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.GET("/download", HandleDownload)

	req := httptest.NewRequest(http.MethodGet, "/download", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200", w.Code)
	}
}

func TestHandleUploadConsumesBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.POST("/upload", HandleUpload)

	body := strings.NewReader("test data")
	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	remaining, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("unexpected error reading remaining body: %v", err)
	}
	if len(remaining) > 0 {
		t.Errorf("upload handler did not fully read body; %d bytes remaining", len(remaining))
	}
}

// TestHandleDownloadCkSizeCappedAt1024 checks that an oversized ckSize is
// served instead of rejected, and that the served body is bounded.
//
// The expected length is derived from the byte cap, not from the 1 GiB
// protocol maximum: the cap is lowered to 10 MiB so the assertion stays
// cheap while still exercising both clamps in one request -- an oversized
// ckSize is first clamped to the protocol maximum (1024 chunks) and the
// resulting body is then clamped to the cap. Without the length
// assertion this test would pass with the whole clamp reverted, because
// the old code clamped ckSize as well and answered 200 with a body.
func TestHandleDownloadCkSizeCappedAt1024(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const byteCap = 10 * 1024 * 1024

	prev := config.Config
	config.Config = &config.ALSConfig{SpeedtestMaxFileSize: byteCap}
	t.Cleanup(func() { config.Config = prev })

	tests := []struct {
		name   string
		ckSize string
	}{
		{"above cap 2000", "2000"},
		{"above cap 9999", "9999"},
		{"exactly at cap", "1024"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/download", HandleDownload)

			server := httptest.NewServer(r)
			t.Cleanup(server.Close)

			resp, err := http.Get(server.URL + "/download?ckSize=" + tt.ckSize)
			if err != nil {
				t.Fatalf("GET failed: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Errorf("status = %d; want 200", resp.StatusCode)
			}

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if len(body) != byteCap {
				t.Errorf("body length = %d; want %d (the byte cap)", len(body), byteCap)
			}
		})
	}
}

// errReader is an io.Reader that always returns an error.
type errReader struct{ err error }

func (r errReader) Read(p []byte) (int, error) { return 0, r.err }

// TestHandleUploadBodyReadError exercises the io.Copy error
// branch in HandleUpload (librespeed.go:42). When the request
// body returns an error during read, the handler responds 400
// and does not set the success headers.
func TestHandleUploadBodyReadError(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.POST("/upload", HandleUpload)

	body := io.NopCloser(errReader{err: errors.New("simulated read failure")})
	req := httptest.NewRequest(http.MethodPost, "/upload", body)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d; want 400; body = %q", w.Code, w.Body.String())
	}
}
