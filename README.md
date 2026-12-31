# AgentFlow

[![CI](https://github.com/dazhongzong/agentflow/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/dazhongzong/agentflow/actions/workflows/ci.yml)

用 Go 构建的多租户 AI 推理网关。网关按租户限制请求、Token 和并发，按实例健康与权重分流，并用 PostgreSQL 账本管理模拟预算。

**同一个模型有两个端点，A 变慢时，应该把多少流量交给 B？** 外部 Agent 通过 MCP 查看分流、首内容延迟和剩余容量，引用两窗证据提出调权建议。独立审批人在治理中心或终端批准并执行，Go 复核权限和版本。Agent 再读取复测结果，解释用户等待是否改善以及是否值得回滚。

[Web 工作台](#web-工作台) · [快速体验](#快速体验) · [实测结果](#一次真实调权) · [架构图](#架构图) · [运行常规服务](#本地启动) · [代码导航](#代码导航)

## Web 工作台

Linux 或 WSL 内使用 Go 1.27.4、Docker Engine、Compose v2、Node.js 22.13+、npm、Make、tar 和 curl。API 采用 host 网络，仅监听回环地址。以下命令使用独立 Compose 项目和持久卷。首次生成密码后妥善保存，复用卷时沿用同一组密码。

```bash
export AF_POSTGRES_PASSWORD="$(openssl rand -hex 24)"
export AF_REDIS_PASSWORD="$(openssl rand -hex 24)"
make web
```

打开 [本地工作台](http://127.0.0.1:8080)，注册后，点「连接密钥 → 创建 1 小时密钥」即可向 Mock 发送消息，在「用量与账单」核对结算。临时密钥只授予推理权限，退出后仍有效至到期或撤销。需要长期使用时，进入「API 密钥」签发并保存一次性明文。可用 `AF_WEB_PORT`、`AF_POSTGRES_PORT`、`AF_REDIS_PORT` 更换端口。运行 `make web-stop` 停止，保留数据。容器只打包静态编译的 Go 程序和迁移，页面内嵌，运行时无需 Node。

[React + TypeScript 前端](frontend/src/main.tsx) 使用 Vite 构建。`make web`、`make build` 和 `make check` 会根据锁文件安装前端依赖并构建页面。直接用 `go build` 开启 Web 前，先执行 `make frontend`。开发时可在已启动本机 Web 服务后运行 `cd frontend && npm run dev`，开发服务器默认转发到 127.0.0.1:8080。登录页位于 `/`，注册页位于 `/register`，管理后台位于 `/admin`，独立治理入口位于 `/governance`。

- 自行启动 API 时用 `AF_WEB=1` 显式开启本地注册。每个新用户名独占一个租户，默认管理员、100,000 模拟额度、仅 Mock。旧 CLI 人员不会被同名注册接管。密码使用 bcrypt，10 至 72 字节。登录签发 1 小时人员凭证并吊销上次登录，退出只撤销当前凭证。页面刷新后需重新登录并粘贴或创建业务 Key。业务 Key 独立管理，支持读模型、推理两项权限和轮换、撤销。
- 工作台使用 SSE 逐段显示内容。点击「停止」中止浏览器接收并向网关传播取消；上游可能已执行。断流或收到错误时保留可见文本，只有完整结束和有效用量才纳入下一轮上下文。按页面账本 ID 在预算页核实结果，停止不保证退款。
- 对话提交时锁定发送按钮。外部客户端为每次逻辑调用生成一个 UUID 放在 `Idempotency-Key`，同一调用始终复用。同租户一旦预留成功即占用此键，普通和流式共享。重试仍经过限流，进入账本后重复返回 409（含改参），不缓存回答。按 `X-Ledger-ID` 查账，执行未知时保留预留，禁止自动重发。省略请求头沿用原有行为。

### 个人工作台、管理后台与独立治理授权

从「个人设置」复制人员 ID 和租户 ID。切换工作区时请使用站内菜单，避免重新登录使已有授权失效。请在两个独立浏览器环境中登录两个不同的演示人员，分别充当提案人和审批人。

1. **用户工作台**。普通注册用户只能访问自己的模型、业务 Key 和账单。部署授权仍是模型可见范围的上限。历史会话默认只留在当前页面。可在「个人设置」选择在本机明文保留最近 30 个会话，按租户和人员区分，退出后仍保留。共享设备请保持关闭。关闭选项可删除本机副本。编辑消息会打开新对话，需手动发送。
2. **平台管理**。默认关闭。部署者核实管理员身份，复制其人员 UUID（不是租户 ID），在启动演示的同一终端执行以下命令。页面刷新后重新登录，侧栏会出现「管理后台」，也可从 `/admin` 直接登录。移除授权时执行 `unset AF_PLATFORM_ADMIN_ID` 后重启服务。
   ```bash
   export AF_PLATFORM_ADMIN_ID=替换为管理员人员UUID
   make web
   ```
   本地演示展示按用户名排序的前 500 条成员关系和最近 20 条平台操作。自己的账户和 CLI 创建的成员只读。对其他 Web 账户，停用会撤销当前登录和依赖该登录的治理授权，并阻止新的业务调用。暂停推理仅阻止业务 Key 请求。恢复后仍有效的业务 Key 可以继续使用，已撤销的人员凭证不会复活。模型开关只限制或恢复已有部署授权。监控图取当前网关进程最近 60 个完整的 5 秒窗口，重启清空，无流量时显示空值或零。
3. **Agent 治理中心**。在「个人设置」展开「独立授权入口」或从 `/governance` 登录。管理员也可从后台侧栏进入。在 Docker 运行期间，由部署者分别执行以下授权。授权绑定当前登录，重新登录后需重新签发。
   ```bash
   docker exec agentflow-web-api-1 /web-govern grant 提案人人员UUID propose
   docker exec agentflow-web-api-1 /web-govern grant 审批人人员UUID approve
   ```
   提案人在「Agent 委托」填入第一条命令返回的第二个值；只读演示把 propose 改为 read。读取路由与证据，评估权重后提交提案。审批人在「人工审批」用当前登录读取变更 UUID，检查共享池范围、权重和两窗证据，按提示输入操作名、空格和完整 UUID。批准、执行、复测验证分别确认，也可以拒绝。平台权限不会授予治理权限，同一人员不能自批。证据不足、版本过期或缺少授权会被服务端拒绝。普通对话不保证形成合格的 SSE 证据，可运行 `make governance-demo` 单独复现[治理流程](docs/GOVERNANCE.md)。

### PostgreSQL 动态业务配置

启用 `AF_WEB=1 AF_GOVERNANCE=pools AF_BUSINESS_CONFIG=1` 后，在「管理后台 → 模型访问」发布租户授权、配额及登记实例启停。新租户默认无授权，旧 Key 随授权同步更新。实例变更须由另一名已获池级授权的人员审批。首次导入前请阅读[切换、校验与回退步骤](docs/BUSINESS_CONFIG.md)。

### 切换到常驻真实模型

先完成上面的注册，从「个人设置」复制租户 ID。沿用同一终端、数据卷和下文的 Python 环境。按硬件能力选择一档，授权多档会分别加载独立进程。

```bash
export AF_QWEN_PYTHON="$PWD/bin/qwen-cache/bin/python"
export AF_QWEN_DIR=/absolute/path/to/Qwen3-0.6B
export AF_QWEN_TENANTS=替换为租户UUID
export AF_QWEN_DEVICE=cuda  # NVIDIA 设备 0，BF16。CPU 模式请移除此变量
make web-local
```

该命令停止容器 API，前台启动宿主机 API，继续使用 Docker 数据服务。等就绪后登录工作台，选择模型。Ctrl+C 后用 `make web` 恢复容器版。真实模型每档单槽、输入含模板最多 256 tokens、输出最多 32 tokens，超长时请新建对话。首次加载失败会阻止启动。常驻进程退出后就绪检查失败，后台等待 1 秒后重新加载，连续加载失败时退避至最多 30 秒，CUDA 预热成功后接收新请求。恢复过程不重放旧请求。所有档位使用相同模拟费率（输入 2、输出 8）。

**原版 Web 实测范围（WSL2、RTX 5070）**。Chromium 中实际运行过 Mock、0.6B、1.7B 与 4B 的 SSE。0.6B 和 1.7B 同一网关同时常驻，按顺序请求，加载后剩余约 6.2 GiB 显存。中途停止 1.7B 后原请求为 pending，保留 768 模拟微单位，重复提交返回 409。就绪探测暂时返回 503，约 17 秒后替换进程预热完成，新请求正常结算。释放两档后单独启动 4B，剩余约 3.2 GiB 显存。没有测试三档同时常驻、双模型并发吞吐或长期故障恢复。下表是独立进程基准，与浏览器端到端耗时分开。运行 `make frontend-test` 检查分片中文、截断、错误帧、事件顺序与用量。

| 模型 ID | 目录 / 授权变量 | 加载秒 | 首内容 ms | 总耗时秒 | 输出 tokens/s |
|---|---|---:|---:|---:|---:|
| qwen3-0.6b | AF_QWEN_DIR / AF_QWEN_TENANTS | 5.801 | 37 | 1.109 | 28.86 |
| qwen3-1.7b | AF_QWEN17_DIR / AF_QWEN17_TENANTS | 4.910 | 48 | 1.404 | 22.79 |
| qwen3-4b | AF_QWEN4_DIR / AF_QWEN4_TENANTS | 7.421 | 66 | 1.817 | 17.61 |

WSL2、RTX 5070，依次加载本地 Qwen3 原版 safetensors（支持分片）。运行 `AF_DEVICE=cuda CUDA_VISIBLE_DEVICES=0 "$AF_QWEN_PYTHON" scripts/bench.py "$AF_QWEN_DIR" "$AF_QWEN17_DIR" "$AF_QWEN4_DIR"`，只传已下载的目录。加载为单次进程启动至加载完成，不含预热。固定中文提示，贪心解码，预热一次再取 5 次中位数。首内容按进程首段非空文本，速率按输出 token 数除以整次生成时间，未计入网关或数据库耗时。

## 快速体验

在 Linux 或 WSL 的 Bash 中准备 Go 1.27.4、Node.js 22.13+、npm、GNU Make、C 编译器（Race Detector）、可用的 Docker 和 Compose v2。首次运行需拉取依赖及镜像。

```bash
git clone https://github.com/dazhongzong/agentflow.git
cd agentflow
make governance-demo
```

默认用 Mock 回放延迟和时间窗口，无需模型权重、API Key 或人工输入。脚本创建临时 PostgreSQL、Redis 和随机端口，退出时清理。脚本验证提案、审批、调权与回滚。查看日志中的分流和 TTFT，检查 `internal/governance` 测试输出 `PASS` 且命令成功退出。详见 [Mock 演练记录](docs/GOVERNANCE.md#ubuntu-2404-实测)。

| 想验证什么 | 入口 | 需要准备 |
| --- | --- | --- |
| 拒批后无法执行、回滚受控 | `make governance-demo` | 两个模拟身份，由脚本驱动 |
| 真实推理下的分流与恢复 | [`make qwen-pair`](#双端点调权演示) | [本地 Qwen 环境](#可选的本地-qwen3-06b)，两个 CPU 进程，自动操作 |
| Agent 能否根据证据提案并复核 | [`make agent-demo`](#agent-与人工联合调权) | 同上，另需可信的 MCP 客户端和独立审批人，预留约 20 分钟 |

三个入口都自建隔离环境，无需先启动常规服务。真实推理请在空闲机器上单独运行。

## 一次真实调权

[PR #22 的联合演示记录](https://github.com/dazhongzong/agentflow/pull/22)中，两个本地 Qwen3-0.6B 进程加载相同权重。全程给 A 的 SSE 请求额外注入 750 ms 等待。首次只有一窗证据，Agent 等到第二窗结束才提交提案。负责人批准、执行并验证后，Agent 回读确认目标版本与生效版本均为 v2。

| 每阶段两窗，共 12 笔 | v1 · 权重 2∶1 | v2 · 权重 1∶1 |
| --- | ---: | ---: |
| A / B 首选次数 | 8 / 4 | 6 / 6 |
| 网关平均首内容等待（TTFT） | 811.8 ms | 654.3 ms |
| A / B 单槽占用率（按 24 秒） | 54% / 16% | 40% / 21% |
| 错误数 | 0 | 0 |

均分后，较少请求走慢端，B 的占用率上升，平均等待缩短。这次建议保留均分。样本小且延迟由人为注入，结果只说明该条件下的流量转移效果，无法推断模型加速或生产吞吐。首次与测试并行时有请求超过 2 秒，整窗作废，上表来自单独重测。此次未做真人回滚。

## 架构图

下图对应[双端点演示的实际装配](internal/governance/pair_integration_test.go)。常规 [API](cmd/api/main.go) 默认关闭治理接口。`AF_GOVERNANCE=single-mock` 只管理原有 Mock 池，`AF_GOVERNANCE=pools` 按模型分别治理。

```mermaid
flowchart TB
  subgraph data["推理请求"]
    client["租户客户端"] --> api["Go HTTP API · 业务 Key 与模型权限"]
    api --> quota["Redis · RPM / TPM / 并发准入"]
    quota --> ledger["模拟预算预留"]
    ledger --> pool["路由池 · 健康 / 权重 / 槽位"]
    pool --> a["Qwen A · 注入等待"]
    pool --> b["Qwen B"]
    a --> usage["按可信用量结算"]
    b --> usage
  end
  pg[("PostgreSQL · 账本 / 证据 / 版本 / 审计")]
  ledger --> pg
  usage --> pg
  subgraph control["治理操作"]
    agent["外部 Agent"] -->|stdio| mcp["MCP · 查询 / 评估 / 提案"]
    human["独立审批人"] --> cli["govern · 审批 / 执行 / 验证"]
    mcp --> admin["Go 管理接口"]
    cli --> admin
  end
  admin --> pg
  pg -->|治理服务同步路由版本| pool
```

Agent 不在推理请求路径上。提案不会直接改变路由，回滚也须重新审批。若推理结果未知，网关保留预算预留，等待可信证据对账，禁止自动退款或重发。详见[调用链与权限边界](docs/ARCHITECTURE.md)。

## 本地启动

使用 Go 1.27.4、Node.js 22.13+、npm、GNU Make 和 Docker Compose。API 需要 PostgreSQL 与 Redis，镜像与连接配置见 [Compose](deploy/compose/compose.yml) 和 [部署约束](docs/ARCHITECTURE.md#部署约束)。配置见 [.env.example](.env.example)。默认监听 `127.0.0.1:8080`，端口设为 0 时从日志读取实际地址。

```bash
# 输入本地密码。PostgreSQL 示例 URL 需要 URL 安全的密码。
read -rsp 'PostgreSQL password: ' AF_POSTGRES_PASSWORD
printf '\n'
read -rsp 'Redis password: ' AF_REDIS_PASSWORD
printf '\n'
export AF_POSTGRES_PASSWORD AF_REDIS_PASSWORD
docker compose -f deploy/compose/compose.yml up -d --wait --wait-timeout 40
export AF_DATABASE_URL="postgres://agentflow:${AF_POSTGRES_PASSWORD}@127.0.0.1:${AF_POSTGRES_PORT:-5432}/agentflow?sslmode=disable"
export AF_REDIS_ADDR="127.0.0.1:${AF_REDIS_PORT:-6379}"
make migrate-up
make build
./bin/agentflow-api
```

在另一终端运行 `curl -i http://127.0.0.1:8080/readyz`，默认配置下就绪应返回 HTTP 200。就绪检查不代表已开通租户或加载模型。用 Ctrl+C 停止 API，再用 `docker compose -f deploy/compose/compose.yml stop postgres redis` 停止服务并保留数据卷。复用 PostgreSQL 卷时使用初始化该卷的密码。

`make migrate-up` 应用 `migrations/` 中的 SQL。用 `./bin/agentflow-migrate version` 查询版本，`./bin/agentflow-migrate down` 回退一个版本。迁移仅依赖 PostgreSQL，空目录在无已应用版本时只初始化迁移元数据并正常退出。遇到 dirty 状态先核对数据库和 SQL。

## 可选的本地 Qwen3-0.6B

Linux CPU，需可信的本地原版 safetensors 权重、配置与分词器。已有兼容环境可跳过安装。以下为实测版本，PyTorch 默认分发包较大，推理仅使用 CPU。验证命令会创建并清理临时 PostgreSQL 和 Redis。

```bash
uv venv --python 3.12 bin/qwen-cache
export AF_QWEN_PYTHON="$PWD/bin/qwen-cache/bin/python"
uv pip install --python "$AF_QWEN_PYTHON" torch==2.13.0 transformers==5.12.1
export AF_QWEN_DIR=/absolute/path/to/Qwen3-0.6B
make qwen
```

正式启动前设置 `AF_QWEN_TENANTS` 为已开通模拟账户的租户 UUID 列表（逗号分隔）。使用该租户业务 Key 调用 `POST /v1/chat/completions`，模型名 `qwen3-0.6b`，可选 `"stream":true`。清空授权列表并重启即可停用，Mock 配置独立。默认冷启动模式按模型单槽加载 CPU 子进程，冷启动计入超时。设置 AF_QWEN_RESIDENT=1 开启常驻。

### 按模型池治理

先应用迁移 8。旧版本、授权和历史保留在 `mock`，不自动迁移到新池。存在命名池或相关授权时，降级会被拒绝，避免丢失历史。以下配置适用于单网关部署，沿用前面的数据库、Redis、模型路径和租户授权。

```bash
export AF_GOVERNANCE=pools AF_WEB=1
export AF_MOCK_MEMBERS='mock-a=2,mock-b=1,mock-c=1'
export AF_QWEN_MEMBERS='qwen-a=2,qwen-b=1'
make build
./bin/agentflow-api
```

- Mock 的新池 ID 是 `pool.mock`。已配置租户的 Qwen 按模型 ID 建池，分别使用 `AF_QWEN_MEMBERS`、`AF_QWEN17_MEMBERS`、`AF_QWEN4_MEMBERS`。默认每个 Qwen 模型一个实例，只能诊断。每个实例独占一个常驻进程，需预留对应资源。加载失败会报错，不切换到 Mock。
- 每池 1 至 16 个实例，ID 由小写字母、数字、点、短横线、下划线组成，首字符为字母或数字，最长 48 字符。部署权重 1 至 1000，只用于新成员。重启更新成员时保留已有权重，增减成员产生新版本，旧证据和提案失效。普通池使用连续两个 60 秒窗口，每窗每实例至少 100 次成功 SSE，真实模型至少 2 次。单次转移最多 20 个百分点，接收端预计占用必须低于 75%。
- 部署者用 `go run ./cmd/govern grant <人员UUID> propose <池ID>` 签发委托，另用 `approve` 为独立审批人授权。命令行读取命名池时设置 `AF_POOL_ID`。Web 治理中心先点「读取授权池」，选中目标池后查看证据或变更。
- MCP 先调用 `list_pools`，再向 `get_route` 和 `compare_instances` 传入 `PoolID`。以实例 ID 关联 `Route.Instances` 与 `Evidence.Windows[].Instances`。评估和提案使用 `PoolID`、`Base`、`Evidence` 和完整的 `Weights`，例如 `{"qwen-a":1,"qwen-b":1}`。提案另需唯一 `Nonce`，回滚只允许恢复同成员集的上一个版本，需重新审批。保留原有 Mock 的 A/B 兼容接口。
- 浏览器端到端测试使用 `AF_TEST_WEB_PAIR=1 make qwen-pair`。默认启动本机 Chrome，也可通过 `AF_TEST_CHROMIUM` 指定 Chromium。测试在临时数据库创建独立的发送者、提案者和审批者，由 Playwright 操作工作台和审批页。真实人工审批另见下方 `agent-demo`。

### 双端点调权演示

沿用上面的环境变量运行 `make qwen-pair`。隔离网关启动两个常驻 CPU 进程，各加载一份相同权重。全程只给 A 的 SSE 请求注入 750 ms 等待，依次测量 A:B 权重 2:1、1:1、回滚至 2:1。两个测试身份分别提案和审批，脚本也会尝试并核验委托凭证无法自批。常规 API 的常驻开关独立配置。

每阶段两个 12 秒窗口，每 2 秒一笔固定请求。查看实际分流、上游首内容 P95（20 ms 桶下界）、网关平均首内容等待和单槽占用率。两窗均需各端点至少两笔成功，调权前检查接收方空闲及实际、预计占用均低于 75%。每次有效实验包含 36 笔请求。WSL 隔离测试按单调时钟判断采样与证据时效，记录系统时钟跳变，数据库授权和 Redis 准入仍照常校验。仅在明确未派发或已确认结算但采样无效时，WSL 自动测试每阶段最多采集六组，发现 Redis 时间早于上次准入时先等待，如果窗口中途暂停则丢弃该组，所有已结算请求都计入账本与配额核对。其他环境单次超过 2 秒会停止。小样本只用于复现治理效果，不代表吞吐能力。

#### 2026-12-23 Web 工作台与命名池实测

在 WSL2 使用 Chromium 158、两个本地 Qwen3-0.6B CPU 进程。工作台通过页面创建密钥，每 2 秒在新对话中发起同一条 SSE 请求。测试客户端通过 stdio MCP 发现 `qwen3-0.6b`、评估、提交并回读；独立测试账户在审批页面批准、执行、验证和审批回滚。浏览器操作由 Playwright 驱动。慢端始终注入 750 ms。MCP 回读 `improved`。

| 阶段 | 有效样本 | qwen-a / qwen-b | 平均 TTFT | 平均槽位占用 A/B | 窗口输出吞吐 | 错误率 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 基线 v1 | 12 | 8/4 | 715.26 ms | 47.7% / 11.0% | 4 token/s | 0% |
| 调权 v2 | 12 | 6/6 | 597.02 ms | 36.1% / 17.3% | 4 token/s | 0% |
| 回滚 v3 | 12 | 8/4 | 716.91 ms | 47.6% / 12.0% | 4 token/s | 0% |

有效窗口内平均首段等待减少 118.24 ms（16.5%）。输出吞吐按窗口总时间计算，受固定到达速率限制。基线两组因 Redis 时钟等待而丢弃，14 笔已结算请求未计入效果比较。按 `X-Ledger-ID` 核对全部 50 笔，合计 1300 token、模拟花费 5000，冻结和在途均为零。测试使用隔离网关和演示窗口，未评估外部模型的自主决策质量。

#### 2026-12-23 初次双 Qwen 实测

WSL2、CPU、Qwen3-0.6B，固定请求间隔 2 秒，慢端注入 750 ms。测试客户端经 stdio MCP 读取证据、评估和提案，独立测试身份通过 HTTP 批准执行。复测后 MCP 回读 `improved`，再经独立审批回滚。此测试未使用外部推理 Agent 或 Web 人工审批。

| 阶段 | 有效请求 | 分流 A/B | 平均 TTFT | 平均占用 A/B | 输出吞吐 | 窗口内错误 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 基线 v1 | 12 | 8/4 | 748.47 ms | 50.2% / 12.7% | 约 4 token/s | 0 |
| 调权 v2 | 12 | 6/6 | 632.46 ms | 38.9% / 19.8% | 约 4 token/s | 0 |
| 回滚 v3 | 12 | 8/4 | 759.21 ms | 51.2% / 12.5% | 约 4 token/s | 0 |

输出吞吐按整个采样窗口计算。基线和回滚阶段各有一次准入 503，另有一笔账本耗时 164 ms 导致窗口无效。被丢弃的 15 笔已结算推理计入总数，合计 51 笔、1326 token、模拟花费 5100，冻结和在途均为零。

### Agent 故障诊断评测

用 `go test -count=1 -run TestDiagnosisReplay ./internal/governance` 回放七种场景。CI 不需要外部凭证。真实客户端评测另行运行，使用已登录的 Codex CLI 及其模型额度。

```bash
AF_EVAL_CLI="$(command -v codex)" AF_EVAL_MODEL=gpt-5.6-luna make agent-eval
```

每个场景启动独立的只读客户端会话、stdio MCP 进程和本机临时 HTTP 服务，最多 90 秒、10 次服务端调用。只向模型提供合成数据。提案只在内存中计数，没有审批或执行路径。日志分别统计决策命中、证据核验通过及两者同时通过的比例，并记录错误提案尝试、服务端拦截及实际接受次数。详见[评测记录](docs/GOVERNANCE.md#诊断评测)。

### Agent 与人工联合调权

已授权的 Agent 调用 `evaluate_weights` 时，先看 `Allowed`。若为 `false`，按 `Reason` 和 `NextStep` 处理，放弃旧方案。未通过鉴权的请求不返回诊断详情。

| Reason | 处理方式 |
| --- | --- |
| `version_conflict` | 用 `get_route` 核对目标版本和生效版本，等同步完成后重新评估。 |
| `stale_evidence` | 证据 ID 已变。用 `compare_instances` 获取最新两窗，重新判断。 |
| `clock_anomaly`、`window_discontinuity`、`evidence_expired` | 检查时钟及采样连续性，重新采集两个完整窗口。最新窗口结束超过 5 分钟即过期。 |
| `invalid_window`、`insufficient_samples` | 检查错误和样本数，使用新请求补采两窗。禁止重放结果未知的请求。 |
| `instance_unhealthy`、`insufficient_capacity` | 暂停调权，检查探活、熔断和接收端余量。 |
| `latency_gap_insufficient`、`invalid_weight_step` | 未达到持续延迟差要求时继续观察。单次流量占比变化须大于 0 且不超过 20 个百分点。 |
| `policy_or_evidence_blocked` | 核对路由策略、候选权重和上次变更的复测结果。 |

常规部署中，数据库时间回拨或与网关时钟相差超过 3 秒时，服务仍直接拒绝操作。评估通过后，提交、审批和执行各阶段仍会重新校验。

在有独立控制终端的 Linux/WSL 上沿用双端点环境变量，运行 `make agent-demo`。这是约 20 分钟的隔离会话，启动临时数据库、两个真实 Qwen 进程和本地网关。Qwen 承载业务流量，分析由支持 stdio MCP 的外部 Agent 完成。这里依赖同机可信环境，工具权限不能隔离同一系统用户下的恶意进程。全程保持 A 的 750 ms 注入，窗口间暂停业务请求，健康检查继续。

**Web 人工审批联调**。在已配置 0.6B 的同一终端运行 `AF_AGENT_WEB=1 make agent-demo`，使用输出的临时 Web 地址和文件路径。此模式使用隔离的双 Qwen CPU 池和独立临时数据库，常规站点的账户和凭证不通用。

1. 审批人注册临时账户，从「个人设置 → 独立授权入口」进入「Agent 治理中心」，点「复制人员 ID」。保持登录，勿复制租户 ID。部署者核实身份后，在另一个本机终端用 `printf '%s\n' '人员UUID' > 'Reviewer UUID file 显示的完整路径'` 绑定该次登录。审批人密码及凭证不交给 Agent。文件只接受当前隔离会话的 Web 人员 ID。
2. 把输出的 `MCP stdio` 启动器路径提供给可信 MCP 客户端。等 `Ready v1` 后，Agent 读两窗证据、评估并提交；证据无效时禁止继续使用原数据。审批人点「人工审批」及「读取授权池」，选中 `qwen3-0.6b` 后填变更 ID，查看并核对提案。按提示分别输入 `approve ID`、`apply ID` 确认，或拒绝。
3. 等自动复测并出现 `Ready v2`，重新查看同一变更，确认 `verify ID`。Agent 在 MCP 调用 `get_change` 回读验证结论。完成回读后，在 reviewer 文件同目录执行 `touch finish` 结束；只有当前生效版本存在已验证变更才算通过。超时或退出后销毁隔离数据。审批与复测各自受证据、权限和版本约束，不要在此期间并行压测。

Web 模式下，配额准入明确拒绝或已确认结算但窗口无效时，丢弃两窗并用新请求重测，连续三组无效就停止。证据过期或连续性丢失时也需要重测。任何执行结果未知的请求都不会自动重放。早期 WSL2 实测完成了临时 Web 审批身份登记、双 Qwen 基线测量和 Agent 通过 stdio MCP 的路由查询、证据读取与评估。评估返回 `stale_evidence`；后续观测到时钟回拨、空窗和准入 503，未提交本轮提案或完成人工批准、执行、复测验证。下方历史记录使用终端审批。

调整演示采样时钟前，2026-12-23 在 WSL2 上用本地 Qwen3-0.6B 重跑 `make qwen-pair`，三次均停在基线阶段。第一次没有完整窗口，原因未确定。第二次有一笔账本处理耗时 158 ms，超过 100 ms 上限。第三次相邻采样的单调时钟前进 2.009 秒，系统时间前进 7.940 秒，差值超过 1 秒，采样器报告 `clock_anomaly` 并清空窗口。三次都没有发布新权重，无法报告调权收益。这组自动测试与上面的 Web 联调相互独立。

**终端人工审批联调**。不设置 `AF_AGENT_WEB` 时沿用以下流程。

1. 审批人在本机终端保留控制权。把屏幕上的 `MCP stdio` 路径设为同一 Linux 环境下可信客户端的启动命令，无参数。临时启动器只带提案委托，不要复制内容、上传或交给不可信程序。Agent 只使用这七个 MCP 工具，不授予终端或审批凭证。
2. 等待 `Ready v1`，给 Agent 下达下面的任务。核对返回的提案 ID、证据、基线和影响。终端输入 `approve ID` 或 `reject ID`，按提示再次输入完整命令确认。批准后单独输入 `apply ID` 并确认。拒绝后原提案不可执行。
3. 发布后自动同步并同条件复测 24 秒。出现 `Ready v2` 后输入 `verify ID` 并确认，让 Agent 用原 ID 读取结果。若建议恢复，要求它针对最新版本以 `Rollback=true` 另提原权重，重复人工审批、执行和复测。用 `quit` 正常结束并清理，会话数据随之删除。
4. 普通调权须在第二窗结束后 5 分钟内完成审批和执行，提案本身另有 5 分钟期限。超时或证据失效时用 `measure` 重采两窗，原调权提案不能沿用。已执行但复测证据过期时重采后对原 ID 验证。操作结果不明确时先 `get_change ID` 核实。

> 先用 list_pools 发现授权池，后续调用带上 PoolID。用 inspect_pool 查两窗摘要与近期变更，如有 InvalidReason 就放弃旧方案。用 get_route 和 compare_instances 核对目标与生效版本、健康状态和两个完整窗口。引用证据 ID，比较上游首内容 P95、实际分流、单槽占用与网关平均 TTFT，区分注入延迟与模型耗时。证据不足时说明原因并停止。评估将慢端流量下调到两端均分的收益和风险，只有 evaluate_weights 允许时才以唯一 Nonce 调用 submit_proposal，交回 ID 等待人工操作。人工验证后用 get_change 核对生效版本和 Verification，按实测说明保留还是建议回滚，保留无收益或退化结论。

## 验证

- `make check` 验证 Mock 与基础契约，不依赖 Python。只按变更风险选用专项测试。
- `make governance-demo` 演示[调权与回滚](docs/GOVERNANCE.md)。`make attribution` 和 `make load` 用于账本与网关性能复现（见下表）。

### 性能记录

Ubuntu 24.04 历史实测（Mock，不代表真实模型吞吐）：`make load` 的 8/16 组达到 420.87 成功请求/秒，P95 为 26.34 ms。独立的 `make attribution` 以每秒计划 320 笔比较单租户与均匀多租户；单租户采到 844 个锁等待样本，8/32 租户均匀组均为 0。两档合计 10,784 笔已发出全部对账，16 笔未发出。采样不是锁等待次数或精确等待时间；短时实验仅支持热点账户竞争是该负载的重要瓶颈，未改造同步账本。[原始条件与完整数据](https://github.com/dazhongzong/agentflow/blob/1c1a5df391dbbf7b46f7badf58397329d0bc9213/docs/tasks/AF-14.md)。

## 代码导航

| 关注点 | 从这里读起 |
| --- | --- |
| 请求与流式响应 | [HTTP 接口](internal/httpapi) → [推理编排](internal/gateway) → [实例调度](internal/routing) |
| 租户隔离和预算 | [鉴权](internal/auth) · [配额](internal/quota) · [账本](internal/billing) · [数据库迁移](migrations) · [接口与计量契约](docs/DATA_AND_API.md) |
| Agent 能做什么 | [MCP 工具](cmd/mcp) · [人工操作](cmd/govern) · [治理校验](internal/governance) |
| 如何复现 | [Makefile](Makefile) · [隔离环境脚本](scripts/smoke.sh) · [集成测试](tests/integration) |

[当前状态与已知风险](STATUS.md)

本项目采用 [MIT License](LICENSE)。仓库不附带模型权重，第三方组件和模型各自适用其原有许可。
