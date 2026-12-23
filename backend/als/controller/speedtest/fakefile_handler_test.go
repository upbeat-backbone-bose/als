package speedtest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/config"
)

// TestHandleFakeFileStreamsRandomBytes verifies the full handler path
// that was previously broken by an unconditional WaitQueue call: the
// request hangs forever because no queue handler is registered for
// the fakefile endpoint. This test pins the regression.
//
// gin.Stream() requires http.CloseNotifier, which httptest's
// ResponseRecorder does not implement. We run the handler on a real
// httptest.NewServer so the full stream path works.
func TestHandleFakeFileStreamsRandomBytes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := config.Config
	config.Config = &config.ALSConfig{
		SpeedtestFileList: []string{"1MB"},
	}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/file/:filename", HandleFakeFile)

	server := httptest.NewServer(r)
	t.Cleanup(server.Close)

	done := make(chan struct{})
	var (
		status int
		ctype  string
		clen   string
		cdisp  string
	)
	go func() {
		defer close(done)
		resp, err := http.Get(server.URL + "/file/1MB.test")
		if err != nil {
			t.Errorf("GET failed: %v", err)
			return
		}
		// Read and discard the body so the handler can complete.
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Errorf("read body: %v", err)
		}
		_ = resp.Body.Close()
		status = resp.StatusCode
		ctype = resp.Header.Get("Content-Type")
		clen = resp.Header.Get("Content-Length")
		cdisp = resp.Header.Get("Content-Disposition")
	}()

	// The handler must complete -- previously it hung forever.
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("HandleFakeFile did not return within 10s -- regression: stuck on WaitQueue")
	}

	if status != http.StatusOK {
		t.Errorf("status = %d; want 200", status)
	}
	if ctype != "application/octet-stream" {
		t.Errorf("Content-Type = %q; want application/octet-stream", ctype)
	}
	if clen != "1048576" {
		t.Errorf("Content-Length = %q; want 1048576", clen)
	}
	// The disposition makes every browser download the file under a
	// readable name instead of rendering the bytes inline -- a browser
	// that renders them shows nothing at all.
	if cdisp != `attachment; filename="1MB.test"` {
		t.Errorf("Content-Disposition = %q; want %q", cdisp, `attachment; filename="1MB.test"`)
	}
}

// TestHandleFakeFileInvalidFilename covers the 404 path before any
// state was touched.
func TestHandleFakeFileInvalidFilename(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := config.Config
	config.Config = &config.ALSConfig{SpeedtestFileList: []string{"1MB"}}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/file/:filename", HandleFakeFile)

	req := httptest.NewRequest(http.MethodGet, "/file/not-a-fake.txt", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d; want 404", w.Code)
	}
	if !strings.Contains(w.Body.String(), "404") {
		t.Errorf("body = %q; want '404'", w.Body.String())
	}
}

// TestHandleFakeFileNotInAllowlist covers the case where the filename
// matches the regex but is not in config.Config.SpeedtestFileList.
func TestHandleFakeFileNotInAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := config.Config
	config.Config = &config.ALSConfig{
		SpeedtestFileList: []string{"1MB"},
	}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/file/:filename", HandleFakeFile)

	req := httptest.NewRequest(http.MethodGet, "/file/100GB.test", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d; want 404", w.Code)
	}
}

func TestHandleFakeFileInvalidFormatReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := config.Config
	config.Config = &config.ALSConfig{SpeedtestFileList: []string{"1MB"}}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/file/:filename", HandleFakeFile)

	tests := []string{"1MB.txt", "something.test", "test", ""}
	for _, filename := range tests {
		t.Run(filename, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/file/"+filename, http.NoBody)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Errorf("filename=%q: status = %d; want 404", filename, w.Code)
			}
		})
	}
}

// TestHandleFakeFileExceedingCapIsRefused covers the per-response byte
// cap. The size IS on the allow list here -- the list was replaced after
// the configuration was loaded -- so only the explicit cap check can
// refuse it. That is the defence-in-depth layer.
func TestHandleFakeFileExceedingCapIsRefused(t *testing.T) {
	gin.SetMode(gin.TestMode)

	prev := config.Config
	config.Config = &config.ALSConfig{
		SpeedtestFileList:    []string{"1MB", "1GB"},
		SpeedtestMaxFileSize: 100 * 1024 * 1024,
	}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/file/:filename", HandleFakeFile)

	req := httptest.NewRequest(http.MethodGet, "/file/1GB.test", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d; want 404; body = %q", w.Code, w.Body.String())
	}
	if cl := w.Header().Get("Content-Length"); cl != "" {
		t.Errorf("Content-Length = %q; want empty (no oversized response)", cl)
	}
}

// TestHandleFakeFileOverflowSizeIsRefused proves the int64 overflow is
// unreachable from the HTTP surface. "16777217TB" used to wrap to exactly
// 1 TiB -- a positive number that passed the "> 0" sanity check -- and
// would have been served as a terabyte-sized response.
//
// The refusal has to come from the parser, not from the cap: the cap
// check answers "404 file not found", the parser answers "Invalid file
// size". Without the body assertion the test would pass even with the
// overflow fix reverted, because the cap check would refuse the wrapped
// 1 TiB value anyway.
func TestHandleFakeFileOverflowSizeIsRefused(t *testing.T) {
	gin.SetMode(gin.TestMode)

	if _, err := sizeToBytes("16777217TB"); err == nil {
		t.Error("sizeToBytes(\"16777217TB\") must fail: the value overflows int64")
	}

	prev := config.Config
	config.Config = &config.ALSConfig{
		SpeedtestFileList:    []string{"16777217TB"},
		SpeedtestMaxFileSize: 1024 * 1024 * 1024,
	}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/file/:filename", HandleFakeFile)

	req := httptest.NewRequest(http.MethodGet, "/file/16777217TB.test", http.NoBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d; want 404; body = %q", w.Code, w.Body.String())
	}
	if body := w.Body.String(); body != "Invalid file size" {
		t.Errorf("body = %q; want %q (the parser must reject the overflowing size)", body, "Invalid file size")
	}
	if cl := w.Header().Get("Content-Length"); cl != "" {
		t.Errorf("Content-Length = %q; want empty (no oversized response)", cl)
	}
}

// TestHandleFakeFileCaseVariantIsRefused pins that a size label is
// case-sensitive: "100gb" is not a valid label, so no such file is ever
// served.
//
// Two layers refuse a case variant, and the test pins both:
//
//   - the parser: "1gb" is not a size label at all, so sizeToBytes (and
//     therefore config.ParseSize) rejects it;
//   - the request path: the filename pattern and the allow list reject it
//     before the parser is even reached, which is the property the
//     frontend relies on when it turns the configured labels into the
//     size picker.
//
// The body assertion pins which layer refused: a case variant never
// reaches the parser, so the response is the "not found" body and not the
// "Invalid file size" one.
func TestHandleFakeFileCaseVariantIsRefused(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, label := range []string{"1gb", "1Gb", "1gB", "1mb"} {
		if _, err := sizeToBytes(label); err == nil {
			t.Errorf("sizeToBytes(%q) must fail: the unit is case-sensitive", label)
		}
	}

	prev := config.Config
	config.Config = &config.ALSConfig{
		SpeedtestFileList:    []string{"1GB"},
		SpeedtestMaxFileSize: 1024 * 1024 * 1024,
	}
	t.Cleanup(func() { config.Config = prev })

	r := gin.New()
	r.GET("/file/:filename", HandleFakeFile)

	// "01GB" parses to the same byte count as "1GB" but is not the label on
	// the allow list: the match is exact, so a leading zero is refused.
	for _, filename := range []string{"1gb.test", "1Gb.test", "1gB.test", "01GB.test"} {
		t.Run(filename, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/file/"+filename, http.NoBody)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Errorf("filename=%q: status = %d; want 404", filename, w.Code)
			}
			if body := w.Body.String(); body != "404 file not found" {
				t.Errorf("filename=%q: body = %q; want %q (the filename pattern and the allow list refuse it before the parser)",
					filename, body, "404 file not found")
			}
		})
	}
}
