# ZBoard 后端规则

继承 [仓库规则](../AGENTS.md)。先确认当前实现和 [架构测试](architecture/boundaries_test.go)。`architecture/` 里带日期的计划、压测和验收记录只描述当时的状态。

## 修改入口

| 任务 | 实现位置和边界 |
| --- | --- |
| HTTP 接口 | `internal/server` 注册路由，`internal/handler` 做身份、请求与响应适配。通过 `internal/application` 组合用例。新增端点同步 [OpenAPI](api/openapi.yaml) 和前端调用，验证越权、缺失字段与旧客户端 |
| 业务规则 | 在 `internal/capabilities/<领域>` 定义行为和最小依赖接口。HTTP、后台任务与插件复用同一能力。领域层不引入 HTTP、GORM、持久化模型或具体适配器 |
| 数据访问 | `internal/adapters/persistence/*store` 承担查询、事务与并发控制。先查业务事实由谁持有，避免在 handler 或插件中复制结算、授权和恢复逻辑 |
| 节点与外部协议 | `internal/capabilities/network` 管发布、维护和回执状态，`internal/adapters/zero` 处理 Zero 契约，`internal/adapters/ssh` 处理 SSH。不在 handler 内拼第二套升级或重试流程 |
| 插件与扩展 | 先读 [能力归属清单](architecture/capability-ownership.json)。核对 `internal/plugins` 的准入、能力、调用范围和配置版本。公开 SDK 在独立模块 `pkg/pluginapi`。新增契约同步归属与兼容测试 |

## 关键场景怎样验证

- **订单和余额**。金额沿用现有精度和舍入规则。用相同业务标识重复提交、并发回调和扣款后超时验证订单、支付凭据、账本、退款与权益的一致性。断言最终余额和记录数量，不能只看 HTTP 成功。
- **订阅和计量**。以有权访问的具体订阅为边界。测试同用户多订阅、凭据轮换、乱序与重放。四层转发的来源地址最多用于描述对端。没有可靠认证关联时不推定最终用户或计费主体。缓存缺失不能据此结算为零。
- **节点和任务**。区分管理请求已受理、任务完成、运行实例生效、数据面可用。后台写入沿用持久任务、幂等键、租约、审计和执行时权限复核。配置热发布与内核升级分开。丢失确认时按 [发布核对规则](architecture/configuration-publication-recovery.md) 处理，覆盖旧回执、进程重启和后续新意图。
- **网络故障**。先确认请求从面板、节点、独立安装程序还是业务连接发出。记录失败阶段及可安全重试的范围。读取失败可以按契约有界重试。激活、支付等外部写入须先核对副作用。上报在线、反向控制可达、SSH 曾验证和端口转发成功分别取证。
- **数据演进**。保留已发布 SQL，在 [迁移目录](migrations/) 按顺序追加。评估 MySQL 和 SQLite 各自的建库、旧库升级与恢复路径。禁止新增运行时 `AutoMigrate`。现有兼容调用由 [架构测试](architecture/schema_ownership_test.go) 限定，移除调用时同步收缩例外。不要在启动时用空表覆盖缺失的业务证据。

## 验证命令

在 `backend/` 执行。Go 基线见 [go.mod](go.mod)。

- 局部修改用 `gofmt -l` 检查改动文件，运行相关测试和改动包的 `go vet`。例如节点诊断先跑 `go test ./internal/handler -run '^TestNodeDiagnostic'`，确认命中用例。改查询或回执解析还要测对应存储包或 Zero 适配器。
- 改分层、依赖或数据库结构时跑 `go test ./architecture`。改节点可用性判断时，模拟控制在线但一个转发入口缺失，核对受影响的线路和正常入口。
- 全量验证用 `go test ./...`、`go vet ./...` 和 `go build ./cmd/zboard`。本地构建用 `-o` 指向临时目录，避免覆盖已有二进制。
- SDK 改动另跑 `(cd pkg/pluginapi && go test ./... && go vet ./...)`。主模块测试不会跨过独立模块边界。
- 存储改动另跑 `CGO_ENABLED=0 go test ./internal/datastore -run SQLite -count=1`。涉及真实 MySQL 事务、迁移或锁时按 [MySQL 测试说明](architecture/mysql-test-profiles.md) 使用隔离库。明确报告实际执行的 profile，跳过或只列计划无法证明 MySQL 行为。
