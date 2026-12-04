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

// maxDownloadChunksForResponse returns how many 1 MiB chunks a single
// download response may carry: the protocol maximum, further limited by
// the configured per-response byte cap.
//
// The cap is per response, not per connection: a legitimate LibreSpeed
// measurement opens several parallel XHRs (the upstream worker defaults to
// 6 download streams and 3 upload streams), and each of them stays within
// the cap. That is why this limit does not need a concurrency budget.
func maxDownloadChunksForResponse() int {
	limit := config.MaxSpeedtestFileSize() / downloadChunkSize
	if limit > maxDownloadChunks {
		limit = maxDownloadChunks
	}
	if limit < 1 {
		limit = 1
	}
	return int(limit)
}

func HandleDownload(c *gin.Context) {
	c.Writer.WriteHeader(http.StatusOK)
	chunks := 4
	if ckSize, ok := c.GetQuery("ckSize"); ok {
		if ckSizeInt, err := strconv.Atoi(ckSize); err == nil && ckSizeInt > 0 {
			chunks = ckSizeInt
			if limit := maxDownloadChunksForResponse(); chunks > limit {
				chunks = limit
			}
		}
	}

	// The byte total is clamped separately from the chunk count. The
	// chunk count is rounded up to at least one chunk (an empty response
	// would make the throughput measurement meaningless), so a cap smaller
	// than one chunk would be overshot by that single chunk. Clamping the
	// total keeps "a response never exceeds the cap" exact.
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
