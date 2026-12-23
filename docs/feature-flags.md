# 功能开关

**类别**: 核心概念

**最后更新**: 2026-12-23

## 1. 概述

ALS 系统的所有功能都可以通过环境变量动态开关，无需修改代码或重新编译。这种设计使得系统可以灵活部署，仅启用需要的功能，减少资源占用和攻击面。

## 2. 配置系统架构

### 2.1 配置加载流程

```
config.Load()                    # --shell 模式只走到这里
├── GetDefaultConfig()         # 设置默认值
└── LoadFromEnv()              # 从环境变量加载

config.LoadWebConfig()           # HTTP 服务器模式
├── Load()                      # = GetDefaultConfig() + LoadFromEnv()
├── LoadSponsorMessage()        # 加载赞助商信息
├── 检查 iperf3 是否安装
└── 获取公网 IP 和位置信息
```

> `Load()` 只做「默认值 + 环境变量」两件事；`LoadSponsorMessage()` 属于 `LoadWebConfig()`。
> `--shell` 模式（`backend/main.go`）只调用 `config.Load()`，**不会加载赞助商消息**。

### 2.2 配置结构

```go
type ALSConfig struct {
    // 网络配置
    ListenHost string
    ListenPort string
    
    // 服务器信息
    Location        string
    PublicIPv4      string
    PublicIPv6      string
    
    // iPerf3 配置
    Iperf3StartPort int
    Iperf3EndPort   int
    
    // 测速配置
    SpeedtestFileList []string
    SpeedtestMaxFileSize int64
    SponsorMessage    string
    
    // 功能开关
    FeaturePing            bool
    FeatureShell           bool
    FeatureLibrespeed      bool
    FeatureFileSpeedtest   bool
    FeatureSpeedtestDotNet bool
    FeatureIperf3          bool
    FeatureMTR             bool
    FeatureTraceroute      bool
    FeatureIfaceTraffic    bool
    
    // pprof 调试端点开关（内部字段，不下发给前端）
    FeaturePprof bool
}
```

## 3. 功能开关清单

### 3.1 核心功能开关

| 开关名称 | 环境变量 | 默认值 | 影响功能 |
|---------|---------|--------|----------|
| `FeatureShell` | `UTILITIES_FAKESHELL` | `true` | 在线 Shell 控制台 |
| `FeaturePing` | `UTILITIES_PING` | `true` | Ping 测试 |
| `FeatureIperf3` | `UTILITIES_IPERF3` | `true` | iPerf3 带宽测试 |
| `FeatureLibrespeed` | `ENABLE_SPEEDTEST` | `true` | LibreSpeed 测速 |
| `FeatureFileSpeedtest` | `UTILITIES_FILESPEEDTEST` | `true` | 静态文件测速 |
| `FeatureSpeedtestDotNet` | `UTILITIES_SPEEDTESTDOTNET` | `true` | Speedtest.net |

### 3.2 路由跟踪工具

| 开关名称 | 环境变量 | 默认值 | 影响功能 |
|---------|---------|--------|----------|
| `FeatureMTR` | `UTILITIES_MTR` | `true` | MTR 路由诊断 |
| `FeatureTraceroute` | `UTILITIES_TRACEROUTE` | `true` | Traceroute/Nexttrace |

### 3.3 其他功能

| 开关名称 | 环境变量 | 默认值 | 影响功能 |
|---------|---------|--------|----------|
| `FeatureIfaceTraffic` | `DISPLAY_TRAFFIC` | `true` | 实时网卡流量显示 |
| `FeaturePprof` | `ENABLE_PPROF` | `false` | `/debug/pprof/*` 调试端点（默认关闭，fail-closed） |

### 3.4 命名说明

`FeatureShell` / `UTILITIES_FAKESHELL` 控制的**是端到端的「控制台 (Fake Shell)」功能**，不是单一的某个 Go 包。完整链路为：

- 前端 `ui/src/components/Utilities/Shell.vue`（Xterm 终端）
- WebSocket 桥 `backend/als/controller/shell/shell.go`（WS ↔ PTY 双向转发）
- 限制命令实现 `backend/fakeshell/`（白名单命令菜单，`HandleConsole()`）

三层共同构成一个端到端功能，由 `FeatureShell` 一个开关统一控制。详细架构、组件关系与安全机制见 [控制台 (Fake Shell)](console.md#1) 概念文档；最内层 `fakeshell` 包本身的实现见 [FakeShell 模块](fakeshell.md)。

> 命名约定：`Shell` 指整个端到端功能；`Fake Shell` / `fakeshell` 特指命令白名单实现层（基于 `reeflective/console` 库，不是 bash）。flag 名字中保留 `FAKESHELL` 是历史原因，本节起新代码注释请使用「控制台」或「console」描述此功能。

## 4. 配置方式

### 4.1 环境变量配置

**Docker 环境**:

```bash
docker run -d \
  --name looking-glass \
  -e UTILITIES_FAKESHELL=false \
  -e UTILITIES_PING=false \
  -e ENABLE_SPEEDTEST=false \
  --restart always \
  --network host \
  ryachueng/looking-glass-server
```

**Systemd 服务**:

```ini
[Service]
Environment="UTILITIES_FAKESHELL=false"
Environment="UTILITIES_PING=false"
Environment="ENABLE_SPEEDTEST=false"
```

**直接运行**:

```bash
export UTILITIES_FAKESHELL=false
export UTILITIES_PING=false
./als
```

### 4.2 代码实现

**配置加载** (`backend/config/load_from_env.go`):

```go
func LoadFromEnv() {
    envVarsBool := map[string]*bool{
        "DISPLAY_TRAFFIC":           &Config.FeatureIfaceTraffic,
        "ENABLE_SPEEDTEST":          &Config.FeatureLibrespeed,
        "ENABLE_PPROF":              &Config.FeaturePprof,
        "UTILITIES_SPEEDTESTDOTNET": &Config.FeatureSpeedtestDotNet,
        "UTILITIES_PING":            &Config.FeaturePing,
        "UTILITIES_FAKESHELL":       &Config.FeatureShell,
        "UTILITIES_IPERF3":          &Config.FeatureIperf3,
        "UTILITIES_MTR":             &Config.FeatureMTR,
        "UTILITIES_FILESPEEDTEST":   &Config.FeatureFileSpeedtest,
        "UTILITIES_TRACEROUTE":      &Config.FeatureTraceroute,
    }

    for envVar, configField := range envVarsBool {
        if v := os.Getenv(envVar); v != "" {
            *configField = v == "true"
        }
    }
    
    // 处理 SPEEDTEST_FILE_LIST 特殊配置
    if v := os.Getenv("SPEEDTEST_FILE_LIST"); v != "" {
        fileLists := strings.Split(v, " ")
        Config.SpeedtestFileList = fileLists
    }
    
    // 处理 SPEEDTEST_MAX_FILE_SIZE 特殊配置（单次响应字节上限，最大 1GB）
    Config.SpeedtestMaxFileSize = DefaultSpeedtestMaxFileSize
    if v := os.Getenv("SPEEDTEST_MAX_FILE_SIZE"); v != "" {
        size, err := ParseSize(v)
        switch {
        case err != nil:
            log.Default().Printf("WARN: invalid SPEEDTEST_MAX_FILE_SIZE %q: %v; keeping %d bytes", v, err, Config.SpeedtestMaxFileSize)
        case size > MaxSupportedSpeedtestFileSize:
            log.Default().Printf("WARN: SPEEDTEST_MAX_FILE_SIZE %q (%d bytes) exceeds the supported maximum of %d bytes (1GB); keeping %d bytes", v, size, MaxSupportedSpeedtestFileSize, Config.SpeedtestMaxFileSize)
        default:
            Config.SpeedtestMaxFileSize = size
        }
    }
    
    // 校验档位：无法解析或超过上限的档位不会被服务
    // （前端下拉框使用的是过滤后的有效列表 config.SpeedtestFiles()）
    logDroppedSpeedtestFiles(Config.SpeedtestFileList, MaxSpeedtestFileSize())
}
```

**默认配置** (`backend/config/init.go`):

```go
func GetDefaultConfig() *ALSConfig {
    return &ALSConfig{
        ListenHost:      "0.0.0.0",
        ListenPort:      "80",
        Iperf3StartPort: 30000,
        Iperf3EndPort:   31000,
        
        SpeedtestFileList: []string{"1MB", "10MB", "100MB", "1GB"},
        SpeedtestMaxFileSize: DefaultSpeedtestMaxFileSize,
        
        // 所有功能默认启用（pprof 除外）
        FeaturePing:            true,
        FeatureShell:           true,
        FeatureLibrespeed:      true,
        FeatureFileSpeedtest:   true,
        FeatureSpeedtestDotNet: true,
        FeatureIperf3:          true,
        FeatureMTR:             true,
        FeatureTraceroute:      true,
        FeatureIfaceTraffic:    true,
        
        // pprof 调试端点默认关闭，需 ENABLE_PPROF=true 显式开启
        FeaturePprof: false,
    }
}
```

## 5. 路由注册

### 5.1 条件路由

**路由定义** (`backend/als/route.go`):

```go
func SetupHttpRoute(e *gin.Engine) {
    // Session 端点 (始终启用)
    e.GET("/session", session.Handle)
    
    // v1 API 组 (使用 Session Header)
    v1 := e.Group("/method", controller.MiddlewareSessionOnHeader())
    {
        // 条件注册：只有 FeatureIperf3 为 true 时才注册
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
    
    // Session 相关组 (使用 URL 参数)
    session := e.Group("/session/:session", controller.MiddlewareSessionOnUrl())
    {
        if config.Config.FeatureShell {
            session.GET("/shell", shell.HandleNewShell)
        }
    }
    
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
}
```

**说明**:
- 路由在启动时根据配置决定是否注册
- 未启用的功能不会暴露端点
- 减少攻击面和路由表大小

## 6. 前端集成

### 6.1 配置获取

前端通过 SSE 获取服务器配置：

```go
// backend/als/controller/session/session.go
//
// ClientConfig is the minimal projection of ALSConfig that the UI consumes.
// Internal fields (listen_host/port, iperf3 port range) are intentionally
// excluded; the UI must never see them.

type ClientConfig struct {
    ClientIP               string   `json:"my_ip"`
    Location               string   `json:"location"`
    PublicIPv4             string   `json:"public_ipv4"`
    PublicIPv6             string   `json:"public_ipv6"`
    PublicBaseURL          string   `json:"public_base_url"`
    SpeedtestFileList      []string `json:"speedtest_files"`
    SponsorMessage         string   `json:"sponsor_message"`
    FeaturePing            bool     `json:"feature_ping"`
    FeatureShell           bool     `json:"feature_shell"`
    FeatureLibrespeed      bool     `json:"feature_librespeed"`
    FeatureFileSpeedtest   bool     `json:"feature_filespeedtest"`
    FeatureSpeedtestDotNet bool     `json:"feature_speedtest_dot_net"`
    FeatureIperf3          bool     `json:"feature_iperf3"`
    FeatureMTR             bool     `json:"feature_mtr"`
    FeatureTraceroute      bool     `json:"feature_traceroute"`
    FeatureIfaceTraffic    bool     `json:"feature_iface_traffic"`
}

> `location` / `public_ipv4` / `public_ipv6` / `public_base_url` **会随 `Config` 事件下发给客户端**
> （前端 `Information.vue` 依赖前三者展示「位置 / IPv4 / IPv6」；`FileSpeedtest.vue` 依赖
> `public_base_url` 拼出绝对下载链接，该值为空时回退到探测到的公网 IP / IPv6）。**被排除的仅是**
> `listen_host` / `listen_port` 与 iperf3 端口段（`json:"-"`）。

func Handle(c *gin.Context) {
    clientCfg := buildClientConfig(config.Config, c.ClientIP())
    configJson, err := json.Marshal(clientCfg)
    if err != nil {
        log.Default().Printf("session: marshal client config failed: %v", err)
        c.AbortWithStatus(http.StatusInternalServerError)
        return
    }
    c.SSEvent("Config", string(configJson))
}
```

### 6.2 前端使用

**动态 UI 显示** (`ui/src/components/Utilities.vue`):

```vue
<script setup>
const tools = ref([
  {
    labelKey: 'tool_ping',
    show: false,
    enable: false,
    configKey: 'feature_ping',
    componentNode: defineAsyncComponent(() => import('./Utilities/Ping.vue'))
  },
  {
    labelKey: 'tool_shell',
    show: false,
    enable: false,
    configKey: 'feature_shell',
    componentNode: defineAsyncComponent(() => import('./Utilities/Shell.vue'))
  }
])

onMounted(() => {
  for (var tool of tools.value) {
    tool.enable = config.value[tool.configKey] ?? false
  }
})
</script>

<template>
  <n-card v-if="hasToolEnable">
    <template #header>网络工具</template>
    <n-space>
      <template v-for="tool in tools">
        <n-button v-if="tool.enable" @click="tool.show = true">
          {{ t(tool.labelKey) }}
        </n-button>
      </template>
    </n-space>
  </n-card>
</template>
```

**说明**:
- 根据 `config.feature_*` 字段动态显示按钮
- 未启用的功能不显示对应按钮
- 组件懒加载，按需引入

## 7. 使用场景

### 7.1 最小化部署

仅启用 Ping 和测速：

```bash
docker run -d \
  -e UTILITIES_FAKESHELL=false \
  -e UTILITIES_IPERF3=false \
  -e UTILITIES_MTR=false \
  -e UTILITIES_TRACEROUTE=false \
  --network host \
  ryachueng/looking-glass-server
```

### 7.2 安全加固

禁用 Shell 功能：

```bash
docker run -d \
  -e UTILITIES_FAKESHELL=false \
  --network host \
  ryachueng/looking-glass-server
```

### 7.3 资源优化

禁用流量显示（减少系统调用）：

```bash
docker run -d \
  -e DISPLAY_TRAFFIC=false \
  --network host \
  ryachueng/looking-glass-server
```

### 7.4 特殊环境

缺少某些工具的内核环境：

```bash
docker run -d \
  -e UTILITIES_IPERF3=false \  # 无 iperf3
  -e UTILITIES_MTR=false \     # 无 MTR
  -e UTILITIES_TRACEROUTE=false \  # 无 traceroute
  -e UTILITIES_PING=false \    # 无 ping
  --network host \
  ryachueng/looking-glass-server
```

## 8. 功能依赖

### 8.1 系统工具依赖

| 功能 | 必需系统工具 | 检查方式 |
|------|-------------|----------|
| Shell (ping) | `ping` | `exec.LookPath("ping")` |
| Shell (traceroute) | `traceroute` 或 `nexttrace` | `exec.LookPath("traceroute")` |
| Shell (mtr) | `mtr` | `exec.LookPath("mtr")` |
| Shell (speedtest) | `speedtest` | `exec.LookPath("speedtest")` |
| iPerf3 | `iperf3` | `exec.LookPath("iperf3")` |

### 8.2 自动检测

**服务端（iperf3）**:
```go
func LoadWebConfig() {
    // 自动检测 iperf3
    _, err := exec.LookPath("iperf3")
    if err != nil {
        log.Default().Println("WARN: Disable iperf3 due to not found")
        Config.FeatureIperf3 = false
    }
}
```

**FakeShell（逐命令探测）**:
```go
// backend/fakeshell/menu.go:54-61
_, err := exec.LookPath(command)
if err != nil {
    if !showedIsFirstTime {
        fmt.Println("Error: " + command + " is not installed")
    }
    hasNotFound = true
    continue        // 该命令不注册
}
```

**说明**:
- 系统会提示工具缺失警告
- 自动禁用相关功能
- 不影响其他功能运行
- FakeShell 对 **ping / traceroute / nexttrace / speedtest / mtr 逐个命令**做 `exec.LookPath` 探测，
  缺失的命令**只跳过注册**（不修改对应的功能开关），并打印 `Error: <cmd> is not installed`

## 9. 配置验证

### 9.1 启动日志

```
Loading config from environment variables...
Loading config for web services...
WARN: Disable iperf3 due to not found
Listen on: 0.0.0.0:80
```

### 9.2 前端验证

打开浏览器开发者工具：
```javascript
// 查看当前配置
console.log(appStore.config)
```

## 10. 扩展建议

### 10.1 添加新开关

**步骤**:

1. 在 `config/init.go` 中添加字段:
```go
type ALSConfig struct {
    // ...
    FeatureNewTool bool `json:"feature_newtool"`
}

func GetDefaultConfig() *ALSConfig {
    return &ALSConfig{
        // ...
        FeatureNewTool: true,
    }
}
```

2. 在 `config/load_from_env.go` 中添加环境变量映射:
```go
envVarsBool := map[string]*bool{
    // ...
    "UTILITIES_NEWTOOL": &Config.FeatureNewTool,
}
```

3. 在 `route.go` 中条件注册路由:
```go
if config.Config.FeatureNewTool {
    v1.GET("/newtool", newtool.Handle)
}
```

4. 更新前端 `Utilities.vue`:
```javascript
const tools = ref([
  {
    labelKey: 'tool_newtool',
    configKey: 'feature_newtool',
    // ...
  }
])
```

### 10.2 配置验证

添加配置验证逻辑:

```go
func LoadWebConfig() {
    // 验证端口范围
    if Config.Iperf3StartPort >= Config.Iperf3EndPort {
        log.Fatal("Iperf3 port range invalid")
    }
}
```

## 11. 常见问题

### Q1: 如何确定哪些功能被禁用？

查看启动日志，会有类似提示：
```
WARN: Disable iperf3 due to not found
```

### Q2: 配置修改后需要重启吗？

**需要**。配置在启动时加载，修改环境变量后必须重启服务。

### Q3: 可以同时使用多个测速工具吗？

**可以**。三个测速工具互不冲突：
- LibreSpeed (浏览器端)
- 静态文件测速
- Speedtest.net CLI

### Q4: 如何确认功能已禁用？

前端页面不会显示对应按钮。也可以在 Network 面板查看：
- 端点返回 404 表示功能未启用
- 路由不会注册

## 12. 相关文档

- [配置模块](config.md) - 配置加载的详细实现
- [会话机制](session.md) - 配置通过 SSE 推送给客户端
