# 后端核心模块

**模块路径**: `backend/`

**最后更新**: 2026-12-23

## 1. 模块概述

ALS 的后端是使用 Go 1.27.5 构建的 HTTP 服务器，提供网络诊断和测速功能。采用 Gin Web 框架，支持 WebSocket 和 SSE 通信。

**核心职责**:
- HTTP 路由和中间件
- 网络工具执行
- 会话管理
- 配置文件加载
- 静态资源服务

## 2. 启动流程

### 2.1 入口点

**文件**: `backend/main.go`

```go
package main

import (
    "flag"
    "github.com/samlm0/als/v2/als"
    "github.com/samlm0/als/v2/config"
    "github.com/samlm0/als/v2/fakeshell"
)

var shell = flag.Bool("shell", false, "Start as fake shell")

func main() {
    flag.Parse()
    
    if *shell {
        // Fake Shell 模式
        config.IsInternalCall = true
        config.Load()
        fakeshell.HandleConsole()
        return
    }

    // HTTP 服务器模式
    config.LoadWebConfig()
    als.Init()
}
```

### 2.2 启动分支

**分支 1 - Fake Shell**:
```bash
./als --shell
```

执行流程：
1. 设置 `IsInternalCall = true` (跳过日志前缀)
2. 加载配置
3. 启动交互式 Shell 菜单

**分支 2 - HTTP 服务器**:
```bash
./als
```

执行流程：
1. 调用 `config.LoadWebConfig()`
2. 调用 `als.Init()`

## 3. 核心子模块

### 3.1 ALS 模块

**位置**: `backend/als/`

**启动初始化** (`backend/als/als.go`):

```go
func Init() {
    aHttp := alsHttp.CreateServer()

    log.Default().Println(
        "Listen on: " + config.Config.ListenHost + ":" + config.Config.ListenPort
    )
    aHttp.SetListen(config.Config.ListenHost + ":" + config.Config.ListenPort)

    // 配置路由
    SetupHttpRoute(aHttp.GetEngine())

    // 统一的可取消上下文：所有后台任务在 ctx 被取消时退出
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    // 启动后台任务
    if config.Config.FeatureIfaceTraffic {
        go timer.SetupInterfaceBroadcastContext(ctx)
    }
    go timer.UpdateSystemResourceContext(ctx)
    go client.HandleQueue(ctx)
    go cleanupExpiredClients()

    // 优雅停机：收到 SIGINT / SIGTERM 后取消上下文、释放队列、关闭 HTTP 服务
    go func() {
        quit := make(chan os.Signal, 1)
        signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
        <-quit
        log.Default().Println("Shutting down server...")
        cancel()
        // 立即唤醒阻塞在 WaitQueue 的调用方，即使其父 context 仍然存活
        client.ShutdownQueue()
        shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
        defer shutdownCancel()
        if err := aHttp.Shutdown(shutdownCtx); err != nil {
            log.Default().Printf("Server forced to shutdown: %v", err)
        }
    }()

    if err := aHttp.Start(); err != nil {
        reportServerExit(err) // http.ErrServerClosed = 正常关闭，不报"启动失败"
    }
}

// cleanupExpiredClients 绑定 Init 的 ctx：服务器停止时它一起退出
func cleanupExpiredClients(ctx context.Context) {
    if cleanupContext != nil {
        ctx = cleanupContext
    }
    interval := cleanupInterval
    if interval == 0 {
        interval = time.Hour
    }
    tickerC := newTickerForTest
    if tickerC == nil {
        t := time.NewTicker(interval)
        defer t.Stop()
        tickerC = t.C
    }
    for {
        select {
        case <-ctx.Done():
            return
        case <-tickerC:
            removed := client.RemoveExpiredClients()
            if removed > 0 {
                log.Default().Printf(
                    "Cleaned up %d expired sessions\n", removed
                )
            }
        }
    }
}
```

**职责**:
- 创建 HTTP 服务器
- 注册路由
- 启动定时任务（全部 ctx 化，收到停机信号后随 ctx 取消而退出）
- 处理 SIGINT / SIGTERM 优雅停机：取消 ctx → `client.ShutdownQueue()` 释放等待队列 → `aHttp.Shutdown(30s)` 关闭 HTTP 服务

### 3.2 路由模块

**位置**: `backend/als/route.go`

**路由组织**:

```go
func SetupHttpRoute(e *gin.Engine) {
    // 1. Session 端点 (SSE)
    e.GET("/session", session.Handle)

    // 2. v1 API 组 (Session Header)
    v1 := e.Group("/method", controller.MiddlewareSessionOnHeader())
    {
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
    }

    // 3. Session 相关组 (URL 参数)
    session := e.Group("/session/:session", controller.MiddlewareSessionOnUrl())
    {
        if config.Config.FeatureShell {
            session.GET("/shell", shell.HandleNewShell)
        }
    }

    // 说明：父 group 与子 group 各套用了一次 MiddlewareSessionOnUrl()，
    // 两次校验的是同一个 session 参数，行为等价
    speedtestRoute := session.Group("/speedtest", controller.MiddlewareSessionOnUrl())
    {
        if config.Config.FeatureFileSpeedtest {
            speedtestRoute.GET("/file/:filename", speedtest.HandleFakeFile)
        }
        if config.Config.FeatureLibrespeed {
            speedtestRoute.GET("/download", speedtest.HandleDownload)
            speedtestRoute.POST("/upload", speedtest.HandleUpload)
            speedtestRoute.GET("/empty", speedtest.HandleEmpty)
        }
    }

    // 4. 静态资源
    e.GET("/assets/:filename", handleStatisFile) // 路径取自 URL.Path，仅 GET
    e.GET("/", handleStatisFile)
    e.GET("/speedtest_worker.js", handleStatisFile)
    e.GET("/favicon.ico", handleStatisFile)
}
```

**路由图**:

```
├── /session                      # 创建会话（SSE）
├── /method                       # 需要 Session Header
│   ├── /iperf3/server
│   ├── /ping
│   ├── /speedtest_dot_net
│   └── /cache/interfaces
├── /session/:session             # 需要 Session URL 参数
│   ├── /shell
│   └── /speedtest
│       ├── /file/:filename
│       ├── /download
│       └── /upload
└── /debug/pprof                  # Go pprof 调试端点（默认不注册）
    ├── /  ├── /cmdline  ├── /profile  ├── /symbol
    ├── /trace  ├── /allocs  ├── /block  ├── /goroutine
    └── /heap  ├── /mutex  ├── /threadcreate
```

> `/debug/pprof/*` 由 `backend/http/init.go` 的 `registerPprof()` 注册，但**默认不注册**。
> `CreateServer()` 不挂载这组路由；只有 `ENABLE_PPROF=true`（`config.FeaturePprof`）时，
> `backend/als/als.go` 才调用 `(*Server).EnablePprof()` 开启，并在启动日志里打印一行提示。
> 开启后共 11 个路径 / 12 个 handler：
> `GET /debug/pprof/`、`/cmdline`、`/profile`、`/symbol`、`/trace`、`/allocs`、`/block`、`/goroutine`、`/heap`、`/mutex`、`/threadcreate`，以及 `POST /debug/pprof/symbol`。
> **该组不经过 Session 鉴权中间件**，会泄露构建路径与依赖版本 —— 仅在排障期间临时开启。
> 采样时长有上界：读取 `seconds` 的路由（`/profile`、`/trace` 以及 `/allocs`、`/block`、
> `/heap`、`/mutex`、`/goroutine`、`/threadcreate` 等增量档位）其 `seconds` 参数被钳制到 **60 秒**
> （标准库 handler 本身不设上界，否则 `?seconds=999` 会把采样器钉在主机上；
> 浮点写法如 `?seconds=1e9`、`?seconds=NaN` 同样会被拦下）。
> `/cmdline`、`/symbol` 与索引页不读 `seconds`；钳制只改写 `seconds` 这一个参数，
> 其余查询参数按原样透传，因此 `/debug/pprof/symbol` 的符号查询不受影响。
>
> ⚠️ 注意：`net/http/pprof` 的 `init()` 会把 **5 个** handler（`/debug/pprof/`、`/cmdline`、
> `/profile`、`/symbol`、`/trace`）注册到 `http.DefaultServeMux`，
> 与 `ENABLE_PPROF` 无关 —— 开关只控制 gin 路由表。因此 HTTP 服务器**绝不能**回落到
> `http.DefaultServeMux`（当前 `Handler` 直连 gin 引擎）；`backend/http/init_test.go` 的
> `TestServerNeverUsesDefaultServeMux` 会守住这一点。

### 3.3 中间件模块

**位置**: `backend/als/controller/middleware.go`

**Session Header 验证**:
```go
func MiddlewareSessionOnHeader() gin.HandlerFunc {
    return func(c *gin.Context) {
        sessionId := c.GetHeader("session")
        clientSession, ok := client.GetClient(sessionId)
        if !ok {
            c.JSON(400, gin.H{
                "success": false,
                "error":   "Invalid session",
            })
            c.Abort()
            return
        }
        c.Set("clientSession", clientSession)
        c.Next()
    }
}
```

**Session URL 参数验证**:
```go
func MiddlewareSessionOnUrl() gin.HandlerFunc {
    return func(c *gin.Context) {
        sessionId := c.Param("session")
        clientSession, ok := client.GetClient(sessionId)
        if !ok {
            c.JSON(400, gin.H{
                "success": false,
                "error":   "Invalid session",
            })
            c.Abort()
            return
        }
        c.Set("clientSession", clientSession)
        c.Next()
    }
}
```

**功能**:
- 解析请求中的 Session ID
- 验证 Session 是否存在和过期
- 将 Session 存入 Context
- 终止无效请求

## 4. 控制器模块

### 4.1 目录结构

```
backend/als/controller/
├── middleware.go       # 中间件
├── session/
│   └── session.go      # 会话管理
├── ping/
│   └── ping.go         # Ping 工具
├── iperf3/
│   └── iperf3.go       # iPerf3 工具
├── speedtest/
│   ├── speedtest_cli.go    # Speedtest.net
│   ├── fakefile.go         # 静态文件测速
│   └── librespeed.go       # LibreSpeed
├── shell/
│   └── shell.go            # Shell 工具
└── cache/
    └── interface.go        # 网卡缓存
```

### 4.2 Session 控制器

**文件**: `backend/als/controller/session/session.go`

**职责**:
- 创建新会话
- 分配 UUID
- SSE 推送配置

**关键代码**:
```go
func Handle(c *gin.Context) {
    // ?resume=<id>&token=<token> 命中存活会话时复用同一个会话对象
    // （同一 channel / 生命周期）。session id 不是凭据：token 不匹配时
    // 不接管该在线会话，直接按新建会话处理。
    resumeID := c.Query("resume")
    resumeToken := c.Query("token")
    var sessionID string
    var clientSession *client.ClientSession
    if resumeID != "" {
        if old, ok := client.GetClient(resumeID); ok && old.MatchesResumeToken(resumeToken) {
            clientSession = old
            sessionID = resumeID
        }
    }
    // 新建路径：先过每 IP 的建会话速率限制（429），再受会话总数上限约束（503）
    rateLimited := false
    if clientSession == nil {
        if !allowSessionCreation(c.ClientIP()) {
            c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "error": "too many sessions"})
            return
        }
        rateLimited = true
        var ok bool
        sessionID, clientSession, ok = createSession(resumeID)
        if !ok {
            c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "session limit reached"})
            return
        }
    }

    // 连接挂载到会话上：旧连接被告知让位（lease 顶替），会话与在途任务不受影响
    lease := clientSession.Attach()
    if lease == nil {
        // 会话在查找与挂载之间被拆除：重新创建一个（同样计入速率限制）
        if !rateLimited {
            if !allowSessionCreation(c.ClientIP()) {
                c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "error": "too many sessions"})
                return
            }
        }
        var ok bool
        sessionID, clientSession, ok = createSession(sessionID)
        if !ok {
            c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "session limit reached"})
            return
        }
        lease = clientSession.Attach()
    }
    defer clientSession.Detach(lease) // 连接结束 → 进入 StaleGrace 宽限期
    defer lease.Release()

    c.Writer.Header().Set("Content-Type", "text/event-stream")
    c.Writer.Header().Set("Cache-Control", "no-cache")
    c.Writer.Header().Set("Connection", "keep-alive")
    c.SSEvent("SessionId", sessionID)
    // resume token：只会出现在该会话自己的 SSE 流里，客户端恢复会话时必须带回
    c.SSEvent("SessionToken", clientSession.ResumeToken())

    // 客户端 IP：默认取 TCP 对端，只有 TRUSTED_PROXIES 中的代理才可提供
    // X-Forwarded-For（否则该头可被伪造，速率限制与 my_ip 都会失效）
    clientCfg := buildClientConfig(configGetter(), c.ClientIP())
    configJson, err := json.Marshal(clientCfg)
    if err != nil {
        log.Default().Printf("session: marshal client config failed: %v", err)
        c.AbortWithStatus(http.StatusInternalServerError)
        return
    }
    c.SSEvent("Config", string(configJson))
    c.Writer.Flush()

    interfaceCacheJson, err := json.Marshal(timer.GetInterfaceCachesSnapshot())
    if err != nil {
        log.Default().Printf("session: marshal interface cache failed: %v", err)
        c.AbortWithStatus(http.StatusInternalServerError)
        return
    }
    c.SSEvent("InterfaceCache", string(interfaceCacheJson))
    c.Writer.Flush()

    for {
        select {
        case <-ctx.Done():
            return
        case msg, ok := <-channel:
            if !ok {
                return
            }
            c.SSEvent(msg.Name, msg.Content)
            c.Writer.Flush()
        }
    }
}
```

**安全要点**：`buildClientConfig` 只把 `*ALSConfig` 中客户端需要的字段投影到 `ClientConfig` DTO。
`ALSConfig` 上**所有**内部字段一律标记 `json:"-"`，不会进入下发载荷：`listen_host`/`listen_port`、
iperf3 端口段（`Iperf3StartPort`/`Iperf3EndPort`）、内部开关 `speedtest_max_file_size` 与 `feature_pprof`，
以及来源白名单与会话上限 `allowed_origins`、`max_sessions`、`session_rate_limit`、`trusted_proxies`；
`location`、`public_ipv4`、`public_ipv6`、`public_base_url` **会随 `Config` 事件下发**——前端 `Information.vue`
依赖它们展示「位置 / IPv4 / IPv6」。

`configGetter` 是测试注入点（生产中读 `config.Config`），便于端到端测试。

### 4.3 Ping 控制器

**文件**: `backend/als/controller/ping/ping.go`

**实现**:
```go
func Handle(c *gin.Context) {
    target := c.Query("target")
    count := c.DefaultQuery("count", "4")
    interval := c.DefaultQuery("interval", "1000")

    c.Writer.Header().Set("Content-Type", "text/plain")
    
    cmd := exec.Command("ping", "-c", count, "-i", interval, target)
    cmd.Stdout = c.Writer
    cmd.Stderr = c.Writer
    
    if err := cmd.Run(); err != nil {
        c.String(http.StatusInternalServerError, err.Error())
    }
}
```

**关键点**:
- 获取目标地址
- 设置输出到响应流
- 实时传输 Ping 结果

### 4.4 iPerf3 控制器

**文件**: `backend/als/controller/iperf3/iperf3.go`

**核心功能**:
- 动态分配端口
- 启动 iPerf3 服务器
- 返回连接信息

```go
func Handle(c *gin.Context) {
    port := allocatePort()  // 在 30000-31000 范围内分配
    
    // 启动 iPerf3 服务器
    cmd := exec.Command("iperf3", "-s", "-p", strconv.Itoa(port))
    cmd.Start()

    c.JSON(http.StatusOK, gin.H{
        "server": config.Config.PublicIPv4,
        "port":   port,
    })
}
```

### 4.5 Speedtest 控制器

**三个实现**:

1. **Speedtest.net** (`speedtest_cli.go`):
   ```go
   func HandleSpeedtestDotNet(c *gin.Context) {
       cmd := exec.Command("speedtest", "--format=json")
       output, _ := cmd.Output()
       c.Data(http.StatusOK, "application/json", output)
   }
   ```

2. **静态文件测速** (`fakefile.go`):
   ```go
   func HandleFakeFile(c *gin.Context) {
       filename := c.Param("filename")
       // 校验格式 ^(\d+)(KB|MB|GB|TB)\.test$ + 白名单 + 非零大小 + 字节上限
       if !re.MatchString(filename) ||
           !contains(config.SpeedtestFiles(), sizeLabel) ||
           size <= 0 ||
           size > config.MaxSpeedtestFileSize() {
           c.String(404, "404 file not found")
           return
       }
       // 直接流式发送随机字节；不调用 WaitQueue（fakefile 无共享状态）
       c.Header("Content-Length", strconv.FormatInt(size, 10))
       c.Stream(func(w io.Writer) bool {
           buf := make([]byte, 1024*1024)
           rand.Read(buf)
           // ... 分块写入 ...
           return false
       })
   }
   ```
   **注意**：`sizeToBytes` 拒绝 0（防止客户端测速除零）。该端点**不调用** `client.WaitQueue` —— 它没有跨协议状态，且对应路由下没有 queue handler 在跑。

3. **LibreSpeed** (`librespeed.go`):
   ```go
   func HandleDownload(c *gin.Context) {
       // 生成随机数据（默认 4 chunks × 1 MiB；ckSize 参数控制 chunk 数）
       data := make([]byte, 1048576)
       rand.Read(data)
       for i := 0; i < chunks; i++ { c.Writer.Write(data) }
   }
   
   func HandleUpload(c *gin.Context) {
       // 接收数据但不存储
       io.Copy(io.Discard, c.Request.Body)
       c.Status(http.StatusOK)
   }
   
   func HandleEmpty(c *gin.Context) {
       // 空响应体（LibreSpeed empty.php 的等价实现），供 worker 往返请求测量延迟/抖动
       c.Status(http.StatusOK)
   }
   ```

### 4.6 Shell 控制器

**文件**: `backend/als/controller/shell/shell.go`

**职责**:
- WebSocket 升级
- PTY 启动
- 双向转发

**详见**: [控制台](console.md)

## 5. 客户端子模块

**位置**: `backend/als/client/`

### 5.1 会话存储

```go
var (
    clientsMu sync.RWMutex
    Clients   = make(map[string]*ClientSession)
)

type ClientSession struct {
    Channel   chan *Message
    CreatedAt time.Time

    mu    sync.Mutex
    id    string
    lease *Lease        // 当前持有本会话的连接
    timer *time.Timer   // 宽限期定时器

    done      chan struct{} // 关闭即取消所有派生 ctx
    initOnce  sync.Once
    closeOnce sync.Once
}
```

### 5.2 核心函数

**添加会话**:
```go
func AddClient(id string, session *ClientSession) {
    clientsMu.Lock()
    defer clientsMu.Unlock()
    Clients[id] = session
}
```

**获取会话**:
```go
func GetClient(id string) (*ClientSession, bool) {
    clientsMu.RLock()
    defer clientsMu.RUnlock()
    session, ok := Clients[id]
    if ok && time.Since(session.CreatedAt) > sessionExpireDuration {
        return nil, false
    }
    return session, ok
}
```

**移除会话**:
```go
// RemoveClient 只从全局表删除条目，不取消任何在途 ctx。
// 会话 teardown（宽限期届满 / 过期清理）才通过 session.Close() 取消在途 ctx。
func RemoveClient(id string) {
    clientsMu.Lock()
    defer clientsMu.Unlock()
    delete(Clients, id)
}
```

**消息广播**:
```go
func BroadCastMessage(name string, content string) {
    msg := &Message{
        Name:    name,
        Content: content,
    }
    for _, client := range SnapshotClients() {
        client.TrySend(msg)
    }
}
```

**队列处理**:
```go
// HandleQueue 持续排空全局 FIFO 队列，直到 ctx 被取消。
func HandleQueue(ctx context.Context) {
    defer ShutdownQueue()
    for {
        // 队列非空则直接进入 drain，否则阻塞等待唤醒信号
        queueLock.Lock()
        if len(queueEntries) > 0 {
            queueLock.Unlock()
            goto drain
        }
        queueLock.Unlock()

        select {
        case <-ctx.Done():
            ShutdownQueue()
            return
        case <-queueWakeup:
        }

    drain:
        // FIFO 取出队头处理
        ...
    }
}
```
> 该循环**不是定时轮询**：它阻塞在 `queueWakeup` 通道上，由 `WaitQueue` 的非阻塞唤醒写入驱动；
> `ctx` 取消（`SIGINT`/`SIGTERM`）时立即退出并释放仍在排队的条目。

## 6. 定时任务模块

**位置**: `backend/als/timer/`

### 6.1 系统资源更新

**文件**: `backend/als/timer/system.go`

```go
var updateInterval = 5 * time.Second

func UpdateSystemResourceContext(ctx context.Context) {
    var m runtime.MemStats

    t := time.NewTicker(updateInterval)
    defer t.Stop()

    for {
        select {
        case <-ctx.Done():
            return
        case <-t.C:
            runtime.ReadMemStats(&m)
            client.BroadCastMessage("MemoryUsage", strconv.FormatUint(m.Sys, 10))
        }
    }
}
```

> 广播周期 **5 秒**，广播内容为 `m.Sys`（自 Go 运行时向系统申请的字节数，**不是** `m.Alloc`，也不是百分比），
> 事件名为 **`MemoryUsage`**。

### 6.2 网卡流量更新

**文件**: `backend/als/timer/interface_traffic.go`

```go
func SetupInterfaceBroadcastContext(ctx context.Context) {
    ticker := time.NewTicker(1 * time.Second)
    defer ticker.Stop()
    for {
        select {
        case <-ctx.Done():
            return
        case <-ticker.C:
            updateInterfaceTraffic()
        }
    }
}
```

> 实际取数逻辑在同文件的 `updateInterfaceTraffic()` 中（`net.Interfaces()` → 过滤 `docker*` 前缀与 `lo` → 读取收发字节），
> 广播周期 **1 秒**。

## 7. 配置模块

**位置**: `backend/config/`

**详见**: [config.md](./config.md)

## 8. HTTP 服务模块

**位置**: `backend/http/`

### 8.1 服务器创建

**文件**: `backend/http/init.go`

```go
type Server struct {
    engine     *gin.Engine
    listen     string
    httpServer *http.Server
    mu         sync.Mutex
    // pprofOnce makes EnablePprof idempotent. Registering the same route
    // twice makes gin panic, and a panic during start-up would take the
    // whole process down.
    pprofOnce sync.Once
}

func CreateServer() *Server {
    gin.SetMode(gin.ReleaseMode)
    e := &Server{
        engine: gin.Default(),
        listen: ":8080",
    }
    // 默认不信任任何代理：gin 默认信任全部代理，客户端地址会被 X-Forwarded-For 伪造
    _ = e.engine.SetTrustedProxies(nil)
    return e
}

// SetTrustedProxies 配置哪些反向代理可以提供客户端地址
// （X-Forwarded-For / X-Real-IP）。空列表 = 不信任任何代理，客户端地址即 TCP 对端；
// 非法列表整体被拒绝，并回落到"不信任任何代理"。
func (e *Server) SetTrustedProxies(proxies []string) error {
    if len(proxies) == 0 {
        return e.engine.SetTrustedProxies(nil)
    }
    if err := e.engine.SetTrustedProxies(proxies); err != nil {
        // gin 会保留已解析成功的条目，所以必须显式重置
        _ = e.engine.SetTrustedProxies(nil)
        return err
    }
    return nil
}

// EnablePprof 显式开启 /debug/pprof/* 调试端点（默认不注册）
func (e *Server) EnablePprof() {
    e.pprofOnce.Do(func() {
        e.registerPprof()
    })
}

func (e *Server) Start() error {
    e.mu.Lock()
    if e.httpServer != nil {
        e.mu.Unlock()
        return errors.New("server already started")
    }
    e.httpServer = newHTTPServer(e)
    srv := e.httpServer
    e.mu.Unlock()
    return srv.ListenAndServe()
}

func (e *Server) Shutdown(ctx context.Context) error {
    e.mu.Lock()
    srv := e.httpServer
    e.mu.Unlock()
    if srv == nil {
        return nil
    }
    log.Default().Println("Shutting down HTTP server...")
    return srv.Shutdown(ctx)
}
```

**功能**:
- 设置 Gin 为 Release 模式
- 创建默认引擎（包含 Logger、Recovery 中间件）
- 设置监听地址
- **默认不信任任何代理**（gin 默认信任全部代理，客户端地址会被 `X-Forwarded-For` 伪造）；
  `backend/als/als.go` 在 `CreateServer()` 之后立即调用 `SetTrustedProxies(config.Config.TrustedProxies)`
  安装运营方配置的可信代理列表（`TRUSTED_PROXIES`）
- **默认不注册** `/debug/pprof/*` 调试端点；需显式调用 `EnablePprof()`（由 `ENABLE_PPROF=true` 驱动）
- `Start()` 构造独立 `*http.Server`（带超时）并监听；重复启动返回 `server already started`
- `Shutdown(ctx)` 按传入上下文优雅关闭

**超时配置**（`backend/http/init.go:42-47`）：

| 项 | 值 | 说明 |
|---|---|---|
| `ReadHeaderTimeout` | 10s | 防止 Slowloris 式慢速头部长期占用文件描述符 |
| `ReadTimeout` | 30s | 整个请求体读取上限 |
| `WriteTimeout` | 10m | 响应写出窗口上限；与长连接流式端点（SSE、大文件下载）共享。原为 30s，会误杀空闲 SSE 流，故放宽到 10m |
| `IdleTimeout` | 120s | 回收 keep-alive 空闲连接 |

> `WriteTimeout` 之所以要放宽，是因为 SSE 端点会周期发送 keepalive 注释帧（默认 15s，详见 [interfaces.md](./interfaces.md)）。
> `gosec G112` 要求这四项均非零。

## 9. FakeShell 模块

**位置**: `backend/fakeshell/`

**详见**: [fakeshell.md](./fakeshell.md)

## 10. 嵌入资源模块

**位置**: `backend/embed/`

### 10.1 静态文件嵌入

**文件**: `backend/embed/ui.go`

```go
//go:embed ui
var UIStaticFiles embed.FS
```

**说明**:
- 使用 Go embed 特性
- 编译时将前端构建物嵌入
- 无需额外文件部署

### 10.2 文件服务

**路由** (`backend/als/route.go`):

```go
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
```

**流程**:
1. 从 embed.FS 创建子文件系统（失败返回 500 `Internal server error`）
2. 创建 HTTP 文件服务器
3. 检查文件是否存在（不存在返回 404 `Not found`）
4. 如果存在则服务

## 11. 依赖管理

### 11.1 Go 模块配置

**文件**: `backend/go.mod`

```go
module github.com/samlm0/als/v2

go 1.27.5

require (
    github.com/creack/pty v1.1.24           // PTY 支持
    github.com/gin-gonic/gin v1.12.0        // Web 框架
    github.com/google/uuid v1.6.0           // UUID 生成
    github.com/gorilla/websocket v1.5.4-0.20240701034025-d67f41855da4 // WebSocket
    github.com/miekg/dns v1.1.74            // DNS 解析
    github.com/reeflective/console v0.5.0   // 交互式 CLI
    github.com/samlm0/go-ping v0.1.0        // Ping 库
    github.com/spf13/cobra v1.10.2          // CLI 工具
    github.com/vishvananda/netlink v1.3.1   // 网卡流量统计
)
```

### 11.2 关键依赖说明

**Gin**:
- Web 框架
- 高性能 HTTP 路由
- 中间件支持

**Gorilla WebSocket**:
- WebSocket 实现
- 标准 API
- 高性能

**Cobra**:
- CLI 菜单系统
- 命令解析
- 帮助生成

**PTY**:
- 伪终端模拟
- 真实终端体验
- 支持 ANSI 控制码

## 12. 错误处理

### 12.1 错误响应

ALS **没有**统一的 `handleError` 辅助函数，错误响应是**内联**写出的。常见两处：

```go
// backend/als/controller/middleware.go:209-214（会话参数非法）
c.AbortWithStatus(http.StatusBadRequest)

// backend/als/route.go:80-83（静态文件系统挂载失败）
c.String(500, "Internal server error")
c.Abort()
```

### 12.2 Context 错误处理

```go
ctx, cancel := session.GetContext(ginC.Request.Context())
defer cancel()
```

**优势**:
- 会话断开自动取消
- 防止僵尸进程
- 清理资源

## 13. 安全实践

### 13.1 命令注入防护

```go
// 使用固定的命令名，不接受用户输入
cmd := exec.CommandContext(ctx, ex, "--shell")

// 参数过滤
re := regexp.MustCompile(`(?m)^-?f$|^-\S+f\S*$`)
for _, str := range args {
    if len(re.FindAllString(str, -1)) != 0 {
        return []string{}, errors.New("dangerous flag")
    }
}
```

### 13.2 WebSocket 认证

```go
func checkOrigin(r *http.Request) bool {
    origin := r.Header.Get("Origin")
    if origin == "" {
        return false
    }
    u, err := url.Parse(origin)
    if err != nil {
        return false
    }
    if u.Host == "" {
        return false
    }
    if u.Scheme != "http" && u.Scheme != "https" {
        return false
    }

    normalized := u.Scheme + "://" + u.Host
    if list := allowedOrigins(); len(list) > 0 {
        for _, allowed := range list {
            if strings.EqualFold(allowed, normalized) {
                return true
            }
        }
        return false
    }

    return strings.EqualFold(u.Host, r.Host)
}
```

**策略**:
- **拒绝空 Origin**（浏览器握手一定携带 Origin，缺失者只可能是非浏览器客户端）
- **未配置 `ALLOWED_ORIGINS`**：仅允许同源（Origin 的 host 必须等于请求 Host）
- **配置了 `ALLOWED_ORIGINS`**：白名单取代同源判断，未列入的来源一律拒绝
- 白名单项形如 `scheme://host[:port]`，比较时忽略大小写

### 13.3 会话隔离

```go
v, _ := c.Get("clientSession")
clientSession := v.(*client.ClientSession)
// 每个请求独立使用自己的会话
```

## 14. 性能优化

### 14.1 Gin Release 模式

```go
gin.SetMode(gin.ReleaseMode)
```

**效果**: 
- 禁用调试日志
- 减少 CPU 使用

### 14.2 缓冲通道

```go
channel := make(chan *client.Message, 64)
```

**优势**:
- 减少阻塞
- 提高吞吐量

### 14.3 读写锁

```go
clientsMu.RLock()  // 读锁，支持并发
defer clientsMu.RUnlock()
```

**适用场景**:
- 读多写少
- 会话查询频繁

## 15. 测试

### 15.1 单元测试

```bash
# 运行所有测试
go test ./...

# 测试特定包
go test ./als/client
go test ./config

# 带覆盖率
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out
```

### 15.2 测试示例

**队列测试** (`backend/als/client/queue_test.go`):

```go
func TestHandleQueue(t *testing.T) {
    // 测试消息队列处理
}
```

## 16. 调试技巧

### 16.1 日志输出

```go
log.Default().Println("Loading config from environment variables...")
log.Default().Printf("Cleaned up %d expired sessions\n", removed)
```

### 16.2 调试 HTTP

```bash
# 查看详细请求
curl -v http://localhost/session

# 测试 Ping
curl "http://localhost/method/ping?target=8.8.8.8" \
  -H "Session: <session-id>"
```

### 16.3 WebSocket 调试

```bash
# 使用 wscat
wscat -c ws://localhost/session/<session-id>/shell
```

## 17. 相关文件

- [config.md](./config.md) - 配置模块详解
- [fakeshell.md](./fakeshell.md) - Fake Shell 详解
- [会话机制](session.md) - 核心概念
