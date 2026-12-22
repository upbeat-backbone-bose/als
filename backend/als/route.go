package als

import (
	"io/fs"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/samlm0/als/v2/als/controller"
	"github.com/samlm0/als/v2/als/controller/cache"
	"github.com/samlm0/als/v2/als/controller/iperf3"
	"github.com/samlm0/als/v2/als/controller/ping"
	sessionCtrl "github.com/samlm0/als/v2/als/controller/session"
	"github.com/samlm0/als/v2/als/controller/shell"
	"github.com/samlm0/als/v2/als/controller/speedtest"
	"github.com/samlm0/als/v2/config"
	iEmbed "github.com/samlm0/als/v2/embed"
)

func SetupHttpRoute(e *gin.Engine) {
	e.GET("/session", sessionCtrl.Handle)
	v1 := e.Group("/method", controller.MiddlewareSessionOnHeader())
	if config.Config.FeatureIperf3 {
		v1.GET("/iperf3/server", iperf3.Handle)
	}

	if config.Config.FeaturePing {
		v1.GET("/ping", ping.Handle)
	}

	if config.Config.FeatureSpeedtestDotNet {
		v1.GET("/speedtest_dot_net", speedtest.HandleSpeedtestDotNet)
	}

	if config.Config.FeatureIfaceTraffic {
		v1.GET("/cache/interfaces", cache.UpdateInterfaceCache)
	}

	sessionRoute := e.Group("/session/:session", controller.MiddlewareSessionOnUrl())
	if config.Config.FeatureShell {
		sessionRoute.GET("/shell", shell.HandleNewShell)
	}

	speedtestRoute := sessionRoute.Group("/speedtest", controller.MiddlewareSessionOnUrl())
	if config.Config.FeatureFileSpeedtest {
		speedtestRoute.GET("/file/:filename", speedtest.HandleFakeFile)
	}

	if config.Config.FeatureLibrespeed {
		speedtestRoute.GET("/download", speedtest.HandleDownload)
		speedtestRoute.POST("/upload", speedtest.HandleUpload)
		speedtestRoute.GET("/empty", speedtest.HandleEmpty)
	}

	// Only read methods make sense for a static asset: GET serves the
	// file, HEAD serves the headers only (CDN and proxy cache
	// revalidation use it). The write methods stay unregistered.
	//
	// The path is taken from URL.Path -- not from RequestURI, which
	// also carries the query string ("/assets/app.js?v=1") and would
	// therefore never resolve to a file on disk.
	serveAsset := func(c *gin.Context) {
		filePath := c.Request.URL.Path
		filePath = strings.TrimPrefix(filePath, "/")
		handleStatisFile(filePath, c)
	}
	e.GET("/assets/:filename", serveAsset)
	e.HEAD("/assets/:filename", serveAsset)

	e.GET("/", func(c *gin.Context) {
		filePath := "/index.html"
		filePath = filePath[1:]
		handleStatisFile(filePath, c)
	})

	e.GET("/speedtest_worker.js", func(c *gin.Context) {
		handleStatisFile("speedtest_worker.js", c)
	})

	e.GET("/favicon.ico", func(c *gin.Context) {
		handleStatisFile("favicon.ico", c)
	})
}

func handleStatisFile(filePath string, c *gin.Context) {
	uiFs := iEmbed.UIStaticFiles
	subFs, err := fs.Sub(uiFs, "ui")
	if err != nil {
		log.Default().Printf("static fs sub failed: %v", err)
		c.String(500, "Internal server error")
		c.Abort()
		return
	}
	httpFs := http.FileServer(http.FS(subFs))
	_, err = fs.ReadFile(subFs, filePath)
	if err != nil {
		c.String(404, "Not found")
		c.Abort()
		return
	}
	httpFs.ServeHTTP(c.Writer, c.Request)
}
