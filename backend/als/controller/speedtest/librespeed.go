package speedtest

import (
	"crypto/rand"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/config"
)

// downloadChunkSize is the number of bytes one chunk of the LibreSpeed
// garbage response carries.
const downloadChunkSize = 1024 * 1024

// maxDownloadChunks is the protocol maximum: the upstream LibreSpeed
// worker documents ckSize as "how much garbage data to generate in
// megabytes (4-1024)".
const maxDownloadChunks = 1024

// The per-response byte cap is applied to the response body, not to the
// chunk count: the cap is the real limit and a response may carry any
// number of bytes up to it. Clamping the chunk count instead would round
// the cap down to whole chunks and under-deliver (a 1500 KB cap would
// answer with 1 MiB), while clamping the total delivers exactly
// min(requested, cap) bytes.
//
// The cap is per response, not per connection: a legitimate LibreSpeed
// measurement opens several parallel XHRs (the upstream worker defaults to
// 6 download streams and 3 upload streams), and each of them stays within
// the cap. That is why this limit does not need a concurrency budget.

// downloadChunkCount returns how many 1 MiB chunks one download response
// carries for the given ckSize query value.
//
// The upstream worker asks for a number of megabytes ("how much garbage
// data to generate in megabytes (4-1024)"). A missing or malformed value
// falls back to the default of 4 chunks, and a value above the protocol
// maximum is clamped -- never rejected, so the worker stays compatible.
func downloadChunkCount(ckSize string) int {
	chunks := 4
	if ckSize != "" {
		if n, err := strconv.Atoi(ckSize); err == nil && n > 0 {
			chunks = n
		}
	}
	if chunks > maxDownloadChunks {
		chunks = maxDownloadChunks
	}
	return chunks
}

func HandleDownload(c *gin.Context) {
	c.Writer.WriteHeader(http.StatusOK)
	chunks := downloadChunkCount(c.Query("ckSize"))

	// The byte total is clamped separately from the chunk count. The
	// chunk count is at least one chunk (an empty response would make the
	// throughput measurement meaningless), so a cap smaller than one chunk
	// would be overshot by that single chunk. Clamping the total keeps
	// "a response never exceeds the cap" exact.
	total := int64(chunks) * downloadChunkSize
	if limit := config.MaxSpeedtestFileSize(); total > limit {
		total = limit
	}

	data := make([]byte, downloadChunkSize)
	if _, err := rand.Read(data); err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}

	for total > 0 {
		n := int64(len(data))
		if total < n {
			n = total
		}
		if _, err := c.Writer.Write(data[:n]); err != nil {
			return
		}
		total -= n
	}
}

// HandleEmpty is the librespeed "empty.php" equivalent: a tiny uncacheable
// 200 response that the browser worker round-trips against to measure the
// latency and jitter between the client and this server.
func HandleEmpty(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0, s-maxage=0, post-check=0, pre-check=0")
	c.Header("Pragma", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Status(http.StatusOK)
}

func HandleUpload(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0, s-maxage=0, post-check=0, pre-check=0")
	c.Header("Pragma", "no-cache")
	c.Header("Connection", "keep-alive")
	_, err := io.Copy(io.Discard, c.Request.Body)
	if err != nil {
		c.Status(http.StatusBadRequest)
		return
	}

	c.Header("Connection", "keep-alive")
	c.Status(http.StatusOK)
}
