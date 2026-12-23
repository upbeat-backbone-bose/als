# 会话机制

**类别**: 核心概念

**最后更新**: 2026-12-23

## 1. 概述

ALS 使用基于内存的会话管理机制，用于在无状态 HTTP 环境中维护客户端连接状态。会话是客户端与服务器交互的基础，所有网络工具请求都需要有效的会话 ID。

## 2. 会话生命周期

### 2.1 创建流程

```
客户端                          服务器
  |                              |
  |  GET /session                |
  |----------------------------->|
  |                              | 1. 每 IP 建会话速率限制（超限 → 429）
  |                              | 2. 会话总数上限（超限 → 503）
  |                              | 3. 生成 UUID
  |                              | 4. 创建 ClientSession（含 resume token）
  |                              | 5. 存储到内存 Map
  |                              |
  |  SSE: SessionId              |
  |<-----------------------------|
  |                              |
  |  SSE: SessionToken           |
  |<-----------------------------|
  |                              |
  |  SSE: Config                 |
  |<-----------------------------|
  |                              |
  |  SSE: InterfaceCache         |
  |<-----------------------------|
  |                              |
```

**SSE 重连（resume）**:
`GET /session?resume=<sessionId>&token=<token>` 会**复用同一个会话对象**（同一个 `ClientSession`、
同一个消息 channel、同一个生命周期），并保持同一个 session id（`backend/als/controller/session/session.go`
的 Resume 路径）。旧的 SSE 连接会被"顶替"（lease takeover）并自行退出，但**会话本身与在途的长任务
不受影响**。前端在 EventSource 断线重连时应带上原 session id 与 token，避免重复创建会话。前端实现见
[ui.md](./ui.md) 的「8. SSE 连接管理」。

**resume token**:
session id 本身**不是凭据**——任何拿到它的人都能接管会话。因此每个会话在创建时都会生成一个
随机的 resume token（32 字节，hex 编码），并通过 SSE 事件 `SessionToken` 下发给客户端；
**只有它会出现在该会话自己的 SSE 流里**。恢复会话时必须同时带上 id 与 token：

- token 缺失或与该会话不匹配 → **不接管**该在线会话，请求按"新建会话"处理（发放新的 token；
  id 是否沿用见下文「会话 id 的复用」——若该 id 仍被一个已过期但未清理的会话占用，会被沿用）
- 匹配 → 复用原会话，并再次下发同一个 token（刷新页面的客户端没有记忆，会直接开始新会话）

**注意**：token 通过查询参数传递（`?token=...`），因此 **`/session` 的访问日志属于敏感信息**，
不应在日志中留存或对外公开。

**断线与宽限期**:
会话的生命周期与 SSE 连接**解耦**。连接断开时，会话在 `client.StaleGrace`（默认 60s）宽限期内
继续存活——期间在途的长任务（iperf3、librespeed 上传、shell）继续运行，客户端重连并带上
`?resume=<sessionId>&token=<token>` 即可接管回来。宽限期届满仍未重连，会话被拆除（teardown）：
在途 ctx 被取消，会话从内存 Map 中移除。

**代码实现** (`backend/als/controller/session/session.go`):

```go
func Handle(c *gin.Context) {
    // 1. 恢复路径：只有同时带上 session id 与该会话的 resume token
    //    才会复用已有会话对象；否则一律按新建会话处理
    resumeID := c.Query("resume")
    resumeToken := c.Query("token")
    if resumeID != "" {
        if old, ok := client.GetClient(resumeID); ok && old.MatchesResumeToken(resumeToken) {
            clientSession = old
            sessionID = resumeID
        }
    }

    // 2. 新建路径：先过每 IP 的建会话速率限制（429），再受会话总数上限约束（503）
    if clientSession == nil {
        if !allowSessionCreation(c.ClientIP()) {
            c.JSON(http.StatusTooManyRequests, gin.H{"success": false, "error": "too many sessions"})
            return
        }
        var ok bool
        sessionID, clientSession, ok = createSession(resumeID)
        if !ok {
            c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "session limit reached"})
            return
        }
    }

    // 3. 挂载本连接：旧连接被顶替，会话与在途任务不受影响
    lease := clientSession.Attach()
    defer clientSession.Detach(lease)
    defer lease.Release()

    // 4. 通过 SSE 推送会话 ID 与 resume token
    c.SSEvent("SessionId", sessionID)
    c.SSEvent("SessionToken", clientSession.ResumeToken())
    c.SSEvent("Config", configJson)
    c.SSEvent("InterfaceCache", interfaceCacheJson)
    
    // 6. 保持 SSE 连接，持续推送消息
    for {
        select {
        case <-c.Request.Context().Done():
            return
        case <-lease.Takeover():
            return
        case <-clientSession.Done():
            return
        case msg, ok := <-clientSession.Channel:
            // 若租约已被顶替，这条消息属于新连接：还回通道，由新连接投递
            if !deliverMessage(c, clientSession, lease, msg) {
                return
            }
        }
    }
}
```

**交接时的消息归属**：旧连接被顶替的瞬间，如果它已经从共享通道取走了一条消息，
这条消息会被 `HandBack` 放回通道尾部，由新连接投递——消息不会丢。但它排在通道
尾部，可能晚于其后已排队的消息到达（例如 PingEnd 之后才补上最后一条 Ping），
即**顺序不保证**。要严格有序需要把通道换成带序号的每会话消息队列。

**会话数量限制**（仅约束**新建**会话，恢复一个在线会话不受影响）：

- **会话总数上限**：`MAX_SESSIONS`（默认 2048）。达到上限后新建会话返回 **503**
  `{"success":false,"error":"session limit reached"}`；上限内已有会话过期被清理后，
  请求会先清理一次过期会话再重试。
- **每 IP 建会话速率上限**：`SESSION_RATE_LIMIT`（默认 30，即每个客户端 IP 每分钟
  最多新建 30 个会话）。超限返回 **429** `{"success":false,"error":"too many sessions"}`；
  统计窗口为固定的一分钟窗口。`0` 表示不限制。

**客户端 IP 的来源**：速率限制以 `c.ClientIP()` 为键。它默认是 TCP 对端地址，
只有 `TRUSTED_PROXIES` 中列出的代理所提供的 `X-Forwarded-For` 才会被采信——
否则任何客户端都能伪造该头绕过速率限制（部署在 nginx 之后必须配置该项，
例如 `TRUSTED_PROXIES=127.0.0.1/32`）。

**会话 id 的复用**：当客户端带来的 resume id 对应的会话已经过期（会话 id 仍是合法的
UUID 且没有在线会话占用它）时，新建会话会**沿用这个 id**，客户端手里的引用因此
继续有效；旧会话会被关闭。id 不是合法 UUID 时（例如客户端自己编造的值）不会被沿用。

<a id="session-usage-flow"></a>
### 2.2 使用流程

**方式一：Session Header**

```
客户端                          服务器
  |                              |
  |  GET /method/ping            |
  |  Session: <uuid>             |
  |----------------------------->|
  |                              | 验证会话
  |                              |
  |  执行结果                    |
  |<-----------------------------|
```

**代码实现** (`backend/als/controller/middleware.go`):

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

**方式二：URL 参数**

```
客户端                          服务器
  |                              |
  |  GET /session/<uuid>/shell   |
  |----------------------------->|
  |                              | 验证会话
  |                              |
  |  WebSocket Upgrade           |
  |<-----------------------------|
```

**代码实现**:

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

### 2.3 断线与销毁流程

会话的生命周期与 SSE 连接**解耦**：连接断开只是"脱钩"，会话进入宽限期，宽限期
届满才销毁。

```
客户端                          服务器
  |                              |
  |  SSE 连接断开                |
  |----------------------------->|
  |                              | defer: lease.Release()
  |                              |        session.Detach(lease)
  |                              | → 启动 StaleGrace 定时器（默认 60s）
  |                              | 会话与其在途任务继续存活
  |                              |
  |  （宽限期内重连              |
  |   ?resume=id&token=token）    |
  |----------------------------->| 复用同一会话对象（lease 顶替）
  |                              |
  |  （仅带 id 无 token）         |
  |----------------------------->| 不接管 → 新建会话；旧会话在宽限期后被拆除
  |                              |
  |  （宽限期届满仍未重连）       |
  |                              | → teardown: session.Close() 取消在途 ctx
  |                              |            从 Clients 中删除
```

**代码实现** (`backend/als/controller/session/session.go`):

```go
lease := clientSession.Attach()
if lease == nil { /* 会话已被拆除，重新创建 */ }
defer clientSession.Detach(lease) // 进入宽限期（宽限期届满触发 teardown）
defer lease.Release()             // 先释放：新连接等它之后才开始读通道
```

## 3. 会话存储

### 3.1 内存结构

```go
type ClientSession struct {
    Channel   chan *Message  // 消息通道（本会话的所有连接共用）

    CreatedAt time.Time      // 创建时间；每次 Attach 刷新

    mu    sync.Mutex
    id    string
    lease *Lease             // 当前持有本会话的连接
    timer *time.Timer        // 宽限期定时器

    resumeToken string         // 恢复会话所需的随机凭据（32 字节 hex，创建时生成）

    done      chan struct{}  // 关闭即取消所有派生 ctx
    initOnce  sync.Once
    closeOnce sync.Once
}

var (
    clientsMu sync.RWMutex
    Clients   = make(map[string]*ClientSession)
)
```

> 会话不再持有 `ctx` / `cancelFunc` 字段：`GetContext(requestCtx)` 每次调用都
> 派生一个新的 ctx 并返回自己的 `CancelFunc`（调用方必须调用以释放 watcher
> goroutine），取消来源只有两个——请求 ctx 与会话的 `Done()`。

**特点**:
- 线程安全 (`sync.RWMutex`)
- 键为 UUID 字符串
- 值为 ClientSession 对象
- 支持读写锁优化

### 3.2 会话查询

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

**说明**:
- 使用读锁
- 检查过期时间 (24 小时)
- 返回会话和有效性标志

## 4. 会话过期

### 4.1 过期策略

**有效期**: 24 小时

**计算方式**:
```go
const sessionExpireDuration = 24 * time.Hour

// 检查过期
if time.Since(session.CreatedAt) > sessionExpireDuration {
    // 会话过期
}
```

### 4.2 自动清理

**定时器**: 每小时执行一次

**代码实现** (`backend/als/als.go`):

```go
func cleanupExpiredClients(ctx context.Context) {
    ticker := time.NewTicker(1 * time.Hour)
    defer ticker.Stop()
    for {
        select {
        case <-ctx.Done():
            return // 随服务器一起停止
        case <-ticker.C:
            removed := client.RemoveExpiredClients()
            if removed > 0 {
                log.Default().Printf(
                    "Cleaned up %d expired sessions\n",
                    removed
                )
            }
        }
    }
}
```

**清理逻辑** (`backend/als/client/client.go`):

```go
func RemoveExpiredClients() int {
    clientsMu.Lock()
    defer clientsMu.Unlock()
    
    expired := time.Now().Add(-sessionExpireDuration)
    removed := 0
    
    for id, session := range Clients {
        if session.expired() {
            delete(Clients, id)
            session.Close() // teardown：取消该会话的在途 ctx
            removed++
        }
    }
    return removed
}
```

## 5. 消息广播

### 5.1 广播机制

服务器可以向所有活跃会话广播消息：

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

### 5.2 使用场景

**定时广播系统资源**:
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

> 广播周期 **5 秒**；事件名为 **`MemoryUsage`**（不是 `SystemResource`）；载荷是 `m.Sys`
> （Go 运行时向系统申请的字节数，**不是** `m.Alloc`，也不是百分比）。

**定时广播网卡流量**:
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

> 取数逻辑在同文件的 `updateInterfaceTraffic()` 中（`net.Interfaces()` → 过滤 `docker*` 前缀与 `lo`
> → 读取收发字节），广播周期 **1 秒**。

## 6. 安全考虑

### 6.1 会话 ID 生成

- 使用 `uuid.New()` 生成 UUID v4
- 128 位随机性
- 几乎不可预测

### 6.2 会话隔离

- 每个会话独立的消息通道
- Context 隔离
- 互不干扰

### 6.3 会话验证

- 仅检查存在性和过期时间
- 无身份验证 (基于设计)
- 可通过中间件扩展认证

### 6.4 潜在风险

**风险 1**: 会话 ID 泄露导致未授权访问

**缓解**: 
- 会话有效期限制 (24 小时)
- 可通过身份验证增强安全

**风险 2**: 内存消耗过大

**缓解**: 
- 自动清理过期会话
- 会话数量监控

## 7. 性能优化

### 7.1 读写锁优化

```go
// 使用 RWMutex 优化并发读取
clientsMu.RLock()  // 读锁
defer clientsMu.RUnlock()
```

**优势**: 
- 多个读操作可并发
- 写操作独占锁
- 适合读多写少场景

### 7.2 通道缓冲

```go
channel := make(chan *client.Message, 64)
```

**说明**: 
- 缓冲大小 64
- 防止阻塞
- 背压处理

### 7.3 上下文取消

```go
ctx, cancel := session.GetContext(requestCtx)
defer cancel()
```

**优势**: 
- 级联取消
- 资源及时释放
- 防止 goroutine 泄漏

## 8. 客户端集成示例

### 8.1 JavaScript 实现

```javascript
class SessionManager {
    constructor() {
        this.sessionId = null;
        this.eventSource = null;
    }

    async createSession() {
        return new Promise((resolve) => {
            this.eventSource = new EventSource('/session');
            
            this.eventSource.addEventListener('SessionId', (e) => {
                this.sessionId = e.data;
                localStorage.setItem('sessionId', this.sessionId);
                resolve(this.sessionId);
            });

            this.eventSource.addEventListener('Config', (e) => {
                const config = JSON.parse(e.data);
                this.handleConfig(config);
            });
        });
    }

    async request(url, options = {}) {
        if (!this.sessionId) {
            await this.createSession();
        }

        options.headers = {
            ...options.headers,
            'Session': this.sessionId
        };

        const response = await fetch(url, options);
        
        // 会话过期处理
        if (response.status === 400) {
            await this.createSession();
            return this.request(url, options);
        }

        return response;
    }

    close() {
        if (this.eventSource) {
            this.eventSource.close();
        }
    }
}

// 使用示例
const session = new SessionManager();
const pingResult = await session.request('/method/ping?target=8.8.8.8');
```

### 8.2 WebSocket Shell 集成

```javascript
function connectShell(sessionId) {
    const ws = new WebSocket(
        `ws://localhost/session/${sessionId}/shell`
    );
    
    ws.onopen = () => {
        console.log('Shell connected');
        
        // 发送命令
        const cmd = '1ping 8.8.8.8\n';
        ws.send(new TextEncoder().encode(cmd));
    };
    
    ws.onmessage = (event) => {
        const text = new TextDecoder().decode(event.data);
        console.log('Output:', text);
    };
    
    ws.onclose = () => {
        console.log('Shell disconnected');
    };
    
    return ws;
}
```

## 9. 调试技巧

### 9.1 查看当前会话

```bash
# 无法直接查看所有会话
# 但可以通过日志观察
```

### 9.2 模拟会话过期

```go
// 测试时可修改过期时间
const sessionExpireDuration = 10 * time.Second
```

### 9.3 会话泄漏检测

- 监控内存使用
- 记录会话创建/销毁日志
- 使用 pprof 分析

## 10. 扩展建议

### 10.1 添加身份验证

```go
func MiddlewareAuth() gin.HandlerFunc {
    return func(c *gin.Context) {
        // 验证 API Key 或 JWT
        token := c.GetHeader("Authorization")
        if !validateToken(token) {
            c.AbortWithStatus(401)
            return
        }
        c.Next()
    }
}
```

### 10.2 会话持久化

```go
// 使用 Redis 存储会话
func AddClient(id string, session *ClientSession) {
    data, _ := json.Marshal(session)
    redis.Set(ctx, id, data, sessionExpireDuration)
}
```

### 10.3 会话统计

```go
func GetActiveSessionCount() int {
    clientsMu.RLock()
    defer clientsMu.RUnlock()
    return len(Clients)
}
```

## 11. 相关文档

- [接口文档 - 会话管理](interfaces.md)
- [系统架构 - 会话管理机制](architecture.md)
