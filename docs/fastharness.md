# FastHarness 网关

设置 `AGENTHOST_HARNESS_URL=http://127.0.0.1:4781` 和至少 32 字符的 `AGENTHOST_HARNESS_TOKEN`，后者须与 Runtime 管理 token 一致。Runtime 以 cloud 模式运行，并配置 FastCAS issuer、允许的 client IDs 与用户 sub ACL。

公开 `/api/harness/v1/*` 保留调用者的 FastCAS Bearer token；不能用 AgentHost 的管理身份代理用户运行。浏览器与产品后端采用同一入口。管理 `/api/harness-admin/v1/profiles` 只允许现有 AgentHost 管理员访问，沿用原管理界面样式；匿名模式不会解除此限制。

FastPPT/Write 使用 workspace profiles，FastFigure 使用 review profiles。模型密钥由管理员写入服务端 profile env，读取和 UI 不回显。修改携带 expectedVersion，避免覆盖其他管理员修改。重启 Runtime 后检查 `/api/harness/v1/info`，再通过真实 FastCAS 用户验证 discovery、项目隔离、取消和审批。

## FastResearch 工作区动态

`POST /api/integrations/fastresearch/workspace` 接收 `{"subject":"CAS 用户 sub"}`，返回 `fastresearch.workspace.v1` 摘要，包含整个实例的在线节点数、会话数、活跃任务数，以及新建任务、运行记录、任务库和执行服务器的快捷入口。`subject` 用于协议兼容。响应仅提供计数和固定入口。

在 **AgentHost 进程**配置 `AGENTHOST_FASTCAS_ISSUER`、`AGENTHOST_FASTCAS_CLIENT_ID` 和 `AGENTHOST_FASTCAS_CLIENT_SECRET`。未设置带前缀的变量时，分别读取共享的 `FASTCAS_ISSUER`、`FASTCAS_CLIENT_ID`、`FASTCAS_CLIENT_SECRET`。Issuer 必须是无路径的 HTTPS origin；本机开发可显式设置 `AGENTHOST_FASTCAS_ALLOW_LOOPBACK_HTTP=true` 允许 loopback HTTP。

调用方必须提供 FastCAS 签发的 RS256 access token：`service=true`、`client_id=fastresearch`（可由 `AGENTHOST_FASTRESEARCH_CLIENT_ID` 替换）、`aud` 包含 AgentHost 配置的 FastCAS client ID，且 scope 包含 `workspace:read`。Go 服务通过 issuer discovery 获取 JWKS 并校验签名、有效期和身份，再使用 AgentHost 的 client secret 做每次请求的实时 introspection。控制台管理 token 和 cookie 不能授权此接口。缺少或无效的本地 FastCAS 配置返回 503；无效、已撤销或无法验证的令牌返回 401。

## 控制台登录与统计

在 FastCAS 注册保密客户端 `agenthost`，允许授权码与 `openid profile`，回调设为 `https://agenthost.fastrd.io/api/auth/fastcas/callback`。AgentHost 使用同一个客户端发送统计，并通过 `AGENTHOST_FASTCAS_REDIRECT_URI` 启用浏览器登录。FastCAS 管理员与持有现有访问密钥的运维人员均可进入控制台。FastCAS 会话以中央访问令牌有效期为限，最长一小时，服务重启后需要重新登录。

`labs.fastrd.io` 和 `agenthost.fastrd.io` 使用同一个 AgentHost 进程与节点注册表。别名通过 `AGENTHOST_FASTCAS_ALIAS_REDIRECT_URI` 使用 `https://labs.fastrd.io/api/auth/fastcas/callback`，两个浏览器入口各自建立会话。旧实例的控制台密钥和节点密钥分别通过 `AGENTHOST_LEGACY_TOKEN`、`AGENTHOST_LEGACY_NODE_TOKEN` 接入同一服务。

使用 FastCAS 登录后，AgentHost 记录成功登录次数（`logins`）、前台活动时长（`active_seconds`）和成功发起的运行数（`ai_runs`）。事件按 CAS `sub` 归属，在 FastCAS 按日聚合。密钥登录没有个人 CAS 身份。

云端 profile 的 `subjects` 使用 `issuer|sub`，例如 `https://cas.fastrd.io|<用户 sub>`；本站 `ADMIN_SUBJECT` 仍仅填写原始 sub。这样切换 issuer 不会复用另一身份源的历史工作区。

`AGENTHOST_HARNESS_URL` 必须是不带路径的 origin；对产品公开的 URL 才是 `https://agenthost.fastrd.io/api/harness/v1`。管理员配置接口映射到 Runtime 的 `/api/harness/v1/configuration/profiles`，读取完整非密钥配置；普通 discovery 仍只返回公开能力。保存必须提交读取时的 `expectedVersion`，省略 env 保留已存密钥。

管理员可通过 `/api/harness-admin/v1/status` 查看运行时的隔离状态。该入口只允许 GET，仍要求现有 AgentHost 管理员身份，不转发用户任务；Runtime 拒绝用管理 token 创建会话或执行任务。前端显示固定镜像与容器引擎是否可用；可用不等于真实提供商和生产容量已经验收。

Runtime 云端执行必须配置固定摘要的 `FASTHARNESS_RUNNER_IMAGE`。缺少隔离配置时返回 `ISOLATION_UNAVAILABLE`，网关保留该错误，不降级到共享主机 CLI。profile env 只允许对应提供商的 API key 和 HTTPS base URL，密钥由容器外模型代理持有。

生产发布使用 `v*-deploy.*` 标签，验证前端和 Go 后由固定版本 FastDeploy 部署同一次构建产物。GitHub Actions 使用 `AGENTHOST_DEPLOY_SSH_*` 连接本机 SSH 配置中的 `fastrd-agenthost`，AgentHost 与 Runtime 分别监听 `127.0.0.1:8081` 和 `127.0.0.1:4781`。产品继续通过 `https://agenthost.fastrd.io/api/harness/v1` 调用。生产云端网关默认关闭本机执行，仅通过独立 Runtime 运行产品任务。可在 FastResearch 管理后台查看当前发布与历史，或从默认分支手动执行回滚 workflow，提供当前 release ID。
