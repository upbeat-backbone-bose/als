package speedtest

import (
	"crypto/rand"
	"fmt"
	"io"
	"regexp"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/config"
)

func contains(slice []string, item string) bool {
	for _, a := range slice {
		if a == item {
			return true
		}
	}
	return false
}

// sizeToBytes converts a size label ("1GB") into a byte count.
//
// The conversion lives in config.ParseSize so the per-response byte cap
// and the file list are parsed by exactly the same code -- and so the
// overflow check happens before the multiplication instead of after it.
func sizeToBytes(size string) (int64, error) {
	return config.ParseSize(size)
}

// HandleFakeFile streams random bytes to the response to back the
// client-side speedtest. The handler is registered under the
// /session/:session group but does NOT call WaitQueue: this endpoint
// has no shared state that needs FIFO serialisation, and the queue
// handler is only running for speedtest-cli / iperf3. Calling
// WaitQueue here would block forever.
func HandleFakeFile(c *gin.Context) {
	filename := c.Param("filename")
	re := regexp.MustCompile(`^(\d+)(KB|MB|GB|TB)\.test$`)

	pos := re.FindStringIndex(filename)
	if pos == nil {
		c.String(404, "404 file not found")
		return
	}

	filename = filename[0 : len(filename)-5]
	if !contains(config.ConfiguredSpeedtestFiles(), filename) {
		c.String(404, "404 file not found")
		return
	}

	size, err := sizeToBytes(filename)
	if err != nil {
		c.String(404, "Invalid file size")
		return
	}
	// The cap is the limit that decides what is servable, and it is
	// enforced here -- where the bytes are produced -- so it holds even if
	// the configured list is replaced at runtime. The client is offered
	// the effective list (config.SpeedtestFiles()), so a tier the cap
	// refuses is not offered in the first place.
	if size > config.MaxSpeedtestFileSize() {
		c.String(404, "404 file not found")
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Length", strconv.FormatInt(size, 10))
	// The disposition makes the browser download the file under a
	// readable name instead of trying to render the bytes inline: the
	// content type is a generic binary stream and the extension is a
	// made-up one, so the rendering is up to the browser -- and a
	// browser that renders it shows nothing at all.
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename+".test"))
	c.Stream(func(w io.Writer) bool {
		buf := make([]byte, 1024*1024)
		if _, err := rand.Read(buf); err != nil {
			return false
		}

		for size > 0 {
			if size < int64(len(buf)) {
				buf = buf[:size]
			}

			if _, err := w.Write(buf); err != nil {
				return false
			}

			size -= int64(len(buf))
		}

		return false
	})
}
