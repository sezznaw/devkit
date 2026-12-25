# devkit

[English](README.md) | **简体中文**

`devkit` 用一条命令创建一个完整可运行的 [Kitex](https://www.cloudwego.io/zh/docs/kitex/)（Thrift）服务：目录结构、Nacos 注册发现、日志、配置、代码生成、CI 和 Dockerfile 一应俱全。它还会自动安装服务所需的工具，并负责后续升级脚手架文件。

## 开始使用

**1. 安装**

```sh
curl -fsSL https://raw.githubusercontent.com/devkit-infra/devkit/main/install.sh | sh
```

二进制装到 `/usr/local/bin`；那里不可写时装到 `~/.local/bin`，这时安装脚本会替你把这个目录加进 PATH（在 `~/.zshrc`，bash 则是 `~/.bashrc` / `~/.bash_profile`，加一行 source `~/.devkit/env`）。开个新 shell，或在当前 shell 里执行 `. "$HOME/.devkit/env"`。

**2. 创建服务**

进入用来放（或将要放）项目服务的目录，执行：

```sh
mkdir -p ~/work/shop && cd ~/work/shop
devkit ngs order
```

不需要任何配置。什么都不设置时，服务的 Go module 是 `shop/order`（目录名 + 服务名），项目共用的 IDL 放在本地 git 仓库 `./idl` 里。公共库固定是 `devkit-infra/devkit-common`，会 clone 一份到 `./kit-common` 供阅读。

```
devkit ngs order
  project /Users/me/work/shop
  module  shop/order

[1/7] Checking tools (git, go, kitex, thriftgo) ✓ 13.4s
        go 1.27.5 (installed now)
        kitex v0.16.3 (installed now)
        thriftgo 0.4.5 (installed now)
[2/7] Preparing IDL repository ✓ 0s
  ports   port 8100 (block 8100-8109), recorded in idl/ports.yaml: commit it with the IDL

[3/7] Preparing common library (team version v0.83.1) ✓ 3.1s
[4/7] Generating service from kitex-service ✓ 0s
[5/7] Writing initial IDL ✓ 0s
[6/7] Generating code and resolving dependencies ✓ 10.3s
[7/7] Creating first commit ✓ 100ms

✓ service order created at /Users/me/work/shop/order (26.8s)
```

```sh
cd order && make run      # 使用 conf/local.yaml：你的电脑和本机上的 Nacos（文件里有启动 Nacos 的 docker 命令）
```

同一个项目里之后再建服务，只需要 `devkit ngs <名字>`。

**这些服务前面的 HTTP 入口用 `devkit nas <名字>`**（new API service）：

```sh
devkit nas gateway
cd gateway && make run      # 你的电脑，本机要有 Nacos 和 Redis（conf/local.yaml 里有启动它们的 docker 命令）
curl 'http://127.0.0.1:8080/ping?message=hi'
```

它是同一种工程，基于 CloudWeGo Hertz。HTTP 接口写在项目的 Thrift IDL 里，用 Hertz 的注解
指明路由（`api.get="/user/:id"`）；`make gen` 用 `hz` 生成路由，并为 `idl.mk` 里列出的 RPC
服务用 `kitex` 生成客户端。配置、Nacos、日志（从 HTTP 请求到最后一个 RPC 服务是同一个
`trace_id`）和优雅退出都与 RPC 服务相同；`hz` 和其他工具一样会自动安装。

**3. 可选：项目设置**

第一次执行会在服务旁边生成一份带注释的 `devkit.yaml`。等你确定代码放在哪里之后再编辑它；另一个项目就是另一个目录，里面放它自己的 `devkit.yaml`。

```yaml
# ~/work/shop/devkit.yaml （每一项都可以不填）
module_prefix: "gitlab.yourcompany.com/shop"            # order 的 module 就是 gitlab.yourcompany.com/shop/order
idl_repo: "git@gitlab.yourcompany.com:shop/idl.git"     # 或 GitHub 上的 owner/repo
```

| 设置项 | 不填时 | 应该填什么 |
|--------|--------|-----------|
| `module_prefix` | 用目录名，如 `shop/order` | 服务代码将来托管的位置。它是每一行 import 的一部分，最好在建很多服务之前定下来 |
| `idl_repo` | 在本地创建 `idl/` git 仓库，不拉取任何东西 | 项目共用的 IDL 仓库：GitHub 上的 `owner/repo`，或任意完整 git 地址（公司 GitLab，SSH 或 HTTPS 均可）。以后再填没有任何代价 |

**还没有 git 服务器时先开工。** `idl_repo` 留空，先在本地开发。之后在服务器上建好 IDL 项目，在 `idl/` 目录里执行：
`git add -A && git commit -m "add idl" && git remote add origin <地址> && git push -u origin main`，
再把 `<地址>` 填进 `idl_repo`，同事就能拿到同一份 IDL。共用的 `idl/` 仓库正是让每个服务都能为其他服务生成客户端代码的基础。

## 生成的内容

```
~/work/shop/
  devkit.yaml               可选的项目设置
  go.work                   让 Go 工具和 IDE 使用 ./kit-common 和你们自己的 ./lib（只存在于本机）
  idl/                      IDL 仓库的 clone；已替你加好 order/order.thrift
  kit-common/                团队当前版本的共享库；"跳转到定义"会落在这里；只读
  lib/                      可选：你们自己的共用纯 Go 模块，列在 go.work 里，打 tag 发版
  order/
    cmd/order/main.go       框架入口；由 devkit update 替换，不要修改
    app/app.go              归你：本服务的 Config、依赖的创建和退出清理
    handler/handler.go      归你：服务结构体、New、Ping；RPC 方法写在 handler/<主题>.go
    handler/codes.go        归你：只有本服务用的常量（业务错误码来自 IDL 的 errors/）
    repo/repo.go            归你：数据库访问，一张表一个文件
    app/jobs.go             归你：定时任务（名字、cron、超时、函数）
    app/verify.go           归你：--verify 跑的部署后检查
    conf/local.yaml         你自己的电脑（不设置 APP_ENV）：注册到本机的 Nacos；每个配置项都有说明
    conf/dev.yaml           公共开发服务器；地址和密码来自 ${环境变量}
    conf/uat.yaml           验收测试环境
    conf/prod.yaml          生产配置，密钥来自 ${环境变量}
    conf/README.md          全部配置项的参考文档，由 devkit 保持最新
    kitex_gen/              生成的代码，已被 git 忽略，只读
    idl.lock                代码是按哪个 IDL 提交生成的；make gen 写
    idl.deps                本服务和它调用的每个服务的 IDL 代数；make gen 写，启动时据此等依赖到位
    .devkit/manifest.json   devkit 记录它管理的文件
    idl.mk                  本服务要为哪些 IDL 生成代码（归你编辑）
    Makefile                tools / gen / build / run / test / docker
    .gitlab-ci.yml            以及/或者 .github/workflows/ci.yml：clone IDL 仓库、
                              重新生成、编译、测试（见下面的"CI"一节）
    Dockerfile
```

**kit-common 库是你项目的一部分。** `ngs` 和 `devkit update` 会让 `kit-common/` 始终检出团队当前发布的版本，并在旁边维护一个 `go.work`，其中列出 `kit-common/` 和每个服务。Go 工具和 IDE 因此会把 `github.com/devkit-infra/devkit-common` 解析到这个目录，"跳转到定义"打开的是你项目里的代码，而不是只读的模块缓存。由于 `kit-common/` 里正好是你的服务锁定的那个发布版本，你本地编出来的和 CI 编出来的完全一致；`go.work` 只存在于你的机器上，CI 和 Docker 构建都看不到它。如果你的 IDE 只打开了单个服务而没有识别到它，请改为打开项目目录。

目录叫 `kit-common/`，是因为项目通常有自己的 `common`，那个名字留给你。用旧版 devkit 创建的项目，共享库检出在 `common/` 里：下一次 `devkit update`（或 `ngs` / `nas`）会把它连同里面的全部内容改名为 `kit-common/`，并重写 `go.work`。不是共享库检出的 `common/` 永远不会被碰。

你们自己的共用 Go 代码放在项目目录下的 `lib/` 模块（有 `lib/go.mod`）：每个服务都可以 import 的纯函数（赔率换算、结算规则），打 git tag 发版，各服务在 `go.mod` 里按版本引用。只要 `lib/go.mod` 存在，`ngs`、`nas` 和 `update` 也会把 `./lib` 写进 `go.work`：引用它的服务直接按这个目录编译，"跳转到定义"也落在这里；新建 `lib/` 之后执行一次 `devkit update`，手动加进去的行会在下次重写时丢失。和 `go.work` 里的其他内容一样，这只对你的电脑生效：CI 编译服务时用的是该服务 `go.mod` 里要求的 `lib` 版本。`lib` 放在私有 GitLab 上时，每台电脑要 `go env -w GOPRIVATE=<GitLab 域名>` 并在 `~/.netrc` 加一行只读 token；CI 模板用 job token 自己写 netrc。（旧项目的 `common/` 模块存在时仍会被列出；新项目用 `lib/`。）

不要修改 `kit-common/`：那里的改动只影响你本机的编译结果。devkit 不会丢弃这类改动，但 `update` 和 `update --check` 会明确提示。对库的修改应当提交到它自己的仓库，通过发布新版本到达所有人。`GOWORK=off go build ./...` 可以按 CI 的方式编译。

**框架文件和你的文件。** 框架由专人统一维护，所以任何只属于某个服务的东西都不放在框架文件里。`main.go`、Makefile、CI 文件、Dockerfile 和 `conf/README.md` 会被 `devkit update` 替换；一旦改动其中某个文件，它以后就无法再被升级。其余文件都归你所有，永远不会被改写。要给服务加自己的配置节，或者加一个 Redis 这样的依赖，改 `app/app.go`：在 `Config` 里加字段，在 `Setup` 里创建客户端并注册 `kitexx.OnShutdown`，再传给 `handler.New(...)`。

日常流程：改 `../idl/order/order.thrift`，执行 `make gen`，在 `handler/` 里实现新方法，`make run`。

**调用其他服务。** 每个服务只为自己需要的 IDL 生成代码，清单写在它的 `idl.mk` 里。要在 `order` 里调用 `user`，把对方的 IDL 加进去并重新生成，客户端代码就出现在 `kitex_gen/user/userservice`：

```makefile
# order/idl.mk
IDLS := order/order.thrift user/user.thrift
```
IDL 的改动向 IDL 仓库提 PR。生成的代码不提交，CI 会重新生成。

### AI 工具

给 AI 编程工具看的开发流程只有一份：IDL 仓库里的 `idl/AGENTS.md`，每个开发者都有。各工具启动时读的文件名不同，
所以用 `devkit ai <工具>` 在项目目录为你用的那个工具写一个指针文件（`devkit ai` 列出全部：claude、cursor、copilot、
gemini、windsurf、junie、kiro、trae、cline、roo、augment、continue、lingma、aider、qwen、iflow、warp，以及任何认 AGENTS.md
的工具用 `agents`）；`--all` 全写，`--clean` 删掉 devkit 写过的。不主动写任何文件，项目目录里只有正在用的。
在项目目录启动 AI，不要进到某个服务里，这样它同时看得到 IDL、各服务和部署。没有指针文件的工具，开始时告诉它读这个文件。

AGENTS.md 放项目的规矩；常做的几种任务的**分步做法**是 skill（开放的 Agent Skills 格式：一个目录一个 `SKILL.md`，开头 `name`、`description`，正文是步骤）。
框架的四个随 devkit 自带：`devkit-rpc-method`、`devkit-gateway-api`、`devkit-gateway-domain`、`devkit-finish`，所有项目一样，和它们描述的框架同一个版本；
项目自己的放 `idl/skills/<名字>/SKILL.md`（和自带同名的覆盖它）。`devkit ai <工具>` 把两者一起复制到 `.agents/skills/`（Codex、Copilot、Cursor、Gemini CLI、Windsurf 读这里）和
`.claude/skills/`（Claude Code 读这里），工具在做那种任务时自动加载；`devkit pull` 和 `devkit update` 刷新副本，`devkit ai --clean` 删掉。自带的 skill 在 devkit 二进制里：本机 devkit 比团队的 `DEVKIT_VERSION` 旧时，这两条命令不动副本，提示先 `devkit self-update`。改源文件，不改副本。

`devkit report` 是收尾那一步：在项目目录里跑，从 git 和构建里取出这次工作的事实——改了哪些仓库、提交和是否已推送、改了哪些文件（改到框架文件会标出）、
IDL 新增的方法 / 结构体 / 错误码、`make lint` / `make test` 结果、`app/verify.go`（部署后检查）有没有改——输出一份 Markdown 汇报，
只给作者留几处 `（填写：…）`：做了什么功能、怎么验证的、还要人做什么。`--since 24h|3d|<提交号>` 定范围，`--no-run` 不跑 lint 和测试，`--json` 给程序读。

### 从本机接管 dev 的一个服务

`devkit takeover <服务>` 让你在 IDE 里（打着断点）启动的那个服务成为 dev 上该服务的实例，只接收带 `X-Dev-Tag: <你的 tag>` 的请求，其他请求照常走 dev 自己的实例。工具开一条 ssh 连接到 dev 的节点（infra 仓库配置的 `takeover` 账号：forced command、只许 TCP 转发），把集群里的地址都转到本机（服务端口 +1000、中间件 +10000），持续刷新 `<服务>/.devkit/takeover.json`，并在本地端口监听期间把本机实例注册进 Nacos 的 `DEV_TAKEOVER` 组。本地服务在工具之后照常启动（IDE 的运行配置不设 `APP_ENV`，或 `make run` 的 local 都行），发现标记文件就进入接管模式并写下 `.devkit/takeover.json.ack`，工具看到这个确认才注册（没看到会说明原因）：用 dev 的配置、隧道地址，不注册、不消费事件、不转发 outbox、不跑延时任务、不开 metrics 端口。路由逻辑在 kit-common（`devroute`）：`APP_ENV=dev` 开，uat 和 prod 关，请求路径上没有它的任何东西。ssh 目标来自 IDL 仓库 devkit.yaml 的 `takeover_ssh`；`~/.devkit/takeover.yaml` 可以按项目覆盖它和 tag（`projects: {<目录名>: {ssh, tag}}`）。`devkit tunnel` 只开同一条连接、不接管任何服务，给本机的数据库客户端或 Nacos 控制台用。

### Lint：团队规矩的机器检查

`devkit lint`（`make lint` 在本机和 CI 里都会跑）按团队规矩检查服务，不管代码是谁写的。通用规则所有项目一样：不许自己连中间件
（要用 `rt.DB`、`rt.Redis`、`rt.Kafka`、`rt.S3`、`rt.Provider`；`no-direct-middleware`）、金额字段必须是 `common.Money`、比例必须是 `common.Decimal`、一律不许浮点
（`money-type`、`rate-type`、`no-float-money`）、文件字段请求里传 `<名>_key`、响应里给 `<名>_url`，不出现 `_path`、客户端不传 URL 也不传文件内容（`file-field`：库里存 key，URL 由服务拼；请求里出现 binary、`_data` / `_base64` 或光秃秃的 `avatar` 都拦）、一个服务一个上传接口 `GetUploadURL(kind, content_type)`，一种文件一个 kind 而不是一个字段一个接口，请求里有文件 key 就必须有它（`upload-method`）、文件不经过网关（`upload-through-gateway`：网关 handler 里不许 `c.FormFile` / multipart、不许 `S3.Put`，客户端对预签名链接直接 PUT）、写方法要有 `request_id`，往下游传的 `request_id` 只能取自正在处理的请求（`request-id-source`：`req.RequestId`、`kitexx.RequestID(ctx)`、`kitexx.SubRequestID(ctx, part)`，不能新生成 UUID 或时间戳）、IDL 方法要有注释（`method-comment`）、网关方法注释的第一句是不超过 12 个字、不带标点的短标题（`method-title`：它是 /docs 左栏的菜单项，说明从第二句起写）、登录、注册、改密码、验证码类接口要标 `// @limit`（`limit`）、
事务里的事件走 `PublishTx`（`outbox`）、不用 `time.AfterFunc` 做延后的事（`delay`，用 `rt.Delay`）、Redis 锁用 `redisx.WithLock` 不自己 `SetNX`（`lock`）、
handler 和 repo 里不放 `sync.Mutex`（`mutex`，只锁得住一个副本）、用 `hertzx.Bind` 不用 `c.BindAndValidate`（`bind`）、handler 包至少有一个测试（`tests`）、
任何返回结构体里不得有 `code`/`msg`（`no-envelope`：方法返回数据结构体，网关 handler 以 `hertzx.OK` / `hertzx.Fail` 结束，壳由框架加一次，RPC 失败是 BizStatusError）、
网关 handler 不直接 `c.JSON`（`envelope-write`）、网关一个领域一个文件，文件名、namespace、路径段三者一致且只 include common（`domain-file`、`domain-path`、`domain-include`）、
分页用 `common.PageReq` / `common.PageInfo`，不许裸的 page / page_size / total 字段（`paging`）、业务错误写 `errcode.Err(code)`，不手写消息字符串（`error-msg`）、
RPC handler 按主题分文件（`handler-split`：handler.go 只放结构体、New、Ping；一个文件最多 `lint.handler_methods` 个 RPC 方法，默认 8）、RPC 服务 IDL 里的每个方法都写进每份 conf 的 callers 规则（`callers-coverage`：kit-common `callers.default deny` 会拒绝没写的）、玩家网关按 callers 规则调得到的 RPC 方法不按请求体的 uid 办事（`rpc-uid-from-ctx`：登录者随上下文传到了 RPC 服务，用 `kitexx.LoginUID(ctx)`，玩家与后台共用的方法用 `kitexx.CheckMemberUID(ctx, uid)`；uid 是被操作对象时在 IDL 方法注释加 `// @target-uid`；要配 `lint.player_gateways`）、RPC 服务每份 conf 的 `identity.anonymous` 与 IDL 上标了 `// @anonymous` 的方法集合一致（`anonymous-coverage`：这个标记就是网关不带登录者可调的契约；IDL 标了 conf 没列、conf 列了 IDL 没标、写 `*` 都报）、网关的 `@public` handler、`Setup` 和 `h.Use(...)` 挂的中间件沿调用链只调被调服务 IDL 上标了 `// @anonymous` 的 RPC 方法（`public-anonymous`：否则 `IDENTITY_REQUIRE_LOGIN` enforce 下被调方回 1004；确实带着刚签出的登录态（`kitexx.WithIdentity` + `WithToken`）的那一行写 `//devkit:lint-ignore public-anonymous` 并说明原因）、Redis 键只用登记给本服务的前缀（`redis-key-owner`：字符串字面量以别的服务在项目键登记表里的前缀开头、或 import 了别的服务的 lib 键构造包就报；框架键 `<种类>:<服务>:*` 由 redisx 加前缀，不手写；要配 `lint.redis_keys`）、服务之间不用 go-redis 的 Pub/Sub（`redis-pubsub`：Redis 客户端上的 `Subscribe` / `PSubscribe` / `SSubscribe` / `Publish` 都拦；跨服务通知发 Kafka 事件，它持久、能回放、按服务授权；确属本服务内部用途加 `//devkit:lint-ignore redis-pubsub`）、事件只发本服务领域的主题（`event-owner`：`events.<x>` 的 x 必须等于服务名去掉 `ser-`，常量也会被解析；`callbacks.*` 只有 `lint.vendor_service` 能发；过渡期的额外生产者写 `lint.event_producers`；消费不限）、表模型只有拥有这张表的服务能用（`model-owner`：非测试代码里引用别的服务的 `model.X` / `mysql.X`、或 `rt.AutoMigrate` 了别人的模型就报；归属表是 `lint.model_owners`，过渡期例外 `lint.model_owner_exceptions`；框架表不受限）、每份 `conf/*.yaml` 都能按服务启动时的方式解析（`conf-yaml`：先展开 `${VAR}` / `${VAR:-默认值}` 再用 yaml.v3 解析，同一层写两遍的键也报；解析不了服务就起不来）、框架文件不许改（`framework-file`）、
go.mod 里公共库的版本等于模板定的版本（`common-version`）、项目的 `kit-common/` 检出必须干净（`common-checkout`：go.work 让本机编译用的就是它）、日志走 zlog（`use-zlog`）、`idl.lock` 要新（`idl-lock`）、表结构放项目的 lib 里（`schema-in-lib`：服务里不写 DDL 字串、不自己 `db.AutoMigrate`、不定义带 `TableName()` 的结构体，表是 lib/model/mysql 的结构体，由 `rt.AutoMigrate` 应用）。
项目自己的规则写在 IDL 仓库的 `devkit.yaml`（本机和 CI 读同一份）：`lint.vendor_service`（调第三方只能在它：`vendor-only`）、`lint.report_service`（只有它能开报表库：`report-only`）、
`lint.money_words`（追加金额字段词）、`lint.errors_dir` + `lint.error_ranges`（错误码只在 Thrift 文件里按领域声明一次，每个码一行说明、落在本领域的号段内，代码里用生成的 `errcode` 常量：
`error-code`、`error-dup`、`error-range`、`error-comment`）、`lint.handler_methods`、`lint.player_gateways`（玩家网关的服务名，本项目 `[ser-api]`：它们调得到的 RPC 方法从上下文取登录者，不信请求体：`rpc-uid-from-ctx`）、`lint.redis_keys`（Redis 键前缀登记表的路径，相对 IDL 目录：一行一个前缀，写所有者和其它允许的服务，`pkg` 行登记 lib 里的键构造包：`redis-key-owner`）、`lint.event_producers`（主题 → 过渡期额外允许发它的服务：`event-owner`）、`lint.model_owners` + `lint.model_owner_exceptions`（每张表的模型归哪个服务、还暂时容忍的跨服务引用：`model-owner`）、`lint.disable`。每条输出都写了该怎么改；有问题退出码 1，CI 停下。某一行确属误报可加 `//devkit:lint-ignore <规则>`。`idl-lock` 规则堵住分仓库的"先推 IDL"陷阱：`make gen` 写 `idl.lock`，
CI 按这个 IDL 提交构建，锁落后于检出或该提交还没推到服务器时，本机 lint 就报错。`idl-deps` 让 `idl.deps` 与之同步：`make gen` 两个一起写，`idl.deps` 里的 IDL 代数就是服务启动时等依赖到位的依据（kit-common 的依赖闸门），发布因此不用排顺序。
服务不在项目目录里时（CI）用 `--idl` 指定 IDL 检出。

### 端口

每个服务的端口来自项目的端口表 `idl/ports.yaml`，由 `devkit ngs` / `devkit nas` 写入：第一个 API 服务是 8080（网关），
其他服务从 8100 起每个占十个端口（8100-8109、8110-8119……）：`+0` 是 RPC 或 HTTP 端口，`+1` 是回调监听，`+2` 到 `+9` 预留。
一个服务四个环境用同一个端口，部署的 values 跟它走。表放在 IDL 仓库是因为每个开发者都有这个检出；和新服务的 IDL 一起提交。
`--set Port=...` 仍然优先。本机 9000-9999 留给转发到 dev 的端口（原端口加 1000），10000 以上是运维工具，不会和服务端口撞。

## CI

服务会得到与其托管平台匹配的流水线配置，依据是 `module_prefix`（没有的话看 `idl_repo`）：

| 托管位置 | 生成的文件 |
|----------|-----------|
| `github.com/...` | `.github/workflows/ci.yml` |
| GitLab（`gitlab.yourcompany.com/...`） | `.gitlab-ci.yml` |
| 还不确定（什么都没配置） | 两份都生成；各平台会忽略对方的文件 |

确定之后，在服务目录里去掉多余的那份：`devkit update --force --set CI=gitlab`（也可以是 `github`、`both`、`none`）。想为整个项目预先指定，在 `devkit.yaml` 里写 `vars: {CI: gitlab}`。

因为生成的代码不提交，两种流水线都会先拉取共用的 IDL 项目，执行 `make tools && make gen`，再编译和测试。IDL 项目的路径取自 `idl_repo`；没有配置 `idl_repo` 时，默认认为服务旁边有一个名为 `idl` 的项目（GitLab 上是 `<分组>/idl`，GitHub 上是 `<所有者>/idl`）。在 GitLab 上，IDL 项目需要放行服务项目的 job token：IDL 项目 → Settings → CI/CD → Job token permissions。

## 工具会自动装好

`ngs` 第一步会检查 git、Go、`kitex` 和 `thriftgo`（`nas` 还有 `hz`）。没有 Go 就从 go.dev 下载到 `~/.devkit/go`；缺生成器就按模板锁定的版本 `go install`，生成器要调用的插件由新服务自己的 `make tools` 装，建服务时会跑一次。只有 git 不会代装（macOS 执行 `xcode-select --install`）。

这次装的工具会自动进以后 shell 的 PATH：devkit 把目录写进 `~/.devkit/env`（每个目录一行带守卫的 `export PATH=...`，source 两次也不会重复），并让你的 shell 配置文件 source 这个文件，只加一次，支持 zsh 和 bash。用别的 shell 就自己加：

```sh
echo '. "$HOME/.devkit/env"' >> ~/.config/<你的 shell>/...   # 你的 shell 启动时读的那个文件
```

## 命令

| 命令 | 什么时候用 |
|------|-----------|
| `devkit ngs <服务名>` | 在当前项目目录下创建 RPC 服务（Kitex） |
| `devkit nas <服务名>` | 在当前项目目录下创建 API 服务（HTTP，Hertz） |
| `devkit update` | 把 devkit 管理的文件（Makefile、CI、Dockerfile、`main.go`、`conf/README*.md`）升级到最新模板。在服务目录内执行只更新该服务；在项目目录下执行则更新全部服务。同时刷新 `devkit ai` 装的 skill 副本。`--check` 只显示版本和本地改动 |
| `devkit self-update` | 升级 devkit 自身。`--check` 只报告 |
| `devkit lint` | 按团队规矩检查服务（`make lint` 跑的就是它），见上文 |
| `devkit hooks` | 装 git pre-push 钩子：每次推送前跑 `make lint && make test`（和 CI 的 test 阶段一样；`--remove` 卸掉，`git push --no-verify` 跳过一次）。`ngs` 和 `update` 也会装 |
| `devkit lock` | 把框架文件和生成物设为只读，编辑器会提示（`ngs`、`update`、`make gen` 都会做；`--unlock` 恢复，`--list` 列出文件，`-q` 是 Makefile 传的）。项目的 `kit-common/` 检出也一起锁。只是提醒：lint、钩子和 CI 仍然说了算 |
| `devkit ai [工具...]` | 写你的 AI 编程工具启动时读的指针文件（CLAUDE.md、.cursorrules……），让它找到 `idl/AGENTS.md`，并把 skill（devkit 自带四个加项目 `idl/skills/` 里的）复制到 `.agents/skills/` 和 `.claude/skills/`。已有的个人文件或个人同名 skill 默认拒绝覆盖（`--force` 显式替换）。不带参数列出工具；`--all` 全写，`--clean` 删掉 devkit 写过的 |
| `devkit auth <gitlab-url>` | 在这台机器上保存一个 GitLab 个人访问令牌（交互式输入）：devkit 调 API、git 走 HTTPS、go 拉私有模块都用它（~/.devkit/hosts.yaml、~/.netrc、GOPRIVATE）。令牌要有 api、read_repository、write_repository 权限 |
| `devkit takeover <服务>` | 从本机接管 dev 的一个服务：只有带 `X-Dev-Tag: <你的 tag>` 的请求会到本机这个实例（IDE 里打断点），其余照常走 dev；一条 ssh 隧道到节点，本地端口在监听时把本机实例注册进 Nacos，写一个标记文件让服务按 dev 配置、经隧道连中间件、不注册、不跑后台任务。停掉就回去。`takeover list` 看谁在接管。需要服务用上 kit-common 的 devroute（只在 `APP_ENV=dev` 开）和节点上的 `takeover` 账号（infra 配） |
| `devkit tunnel` | 从本机连 dev 的中间件：和 takeover 同一条 ssh、只开正向转发（MySQL 13306、Valkey 16379、Nacos 18848、Kafka 19093……中间件 +10000、服务 +1000），部署用的凭据在终端打印一次、不落盘；运行期在 `~/.devkit/forwards/<pid>.json` 登记转发端口以防本机服务误注册进共享 Nacos（只读连接需设 `nacos.register: false`）。在项目目录里跑，连的就是该项目的 dev；Ctrl+C 关闭 |
| `devkit report` | 这次工作的事实汇总（Markdown，留几处给作者填）：改了哪些仓库和文件、提交与推送状态、IDL 新增的方法 / 结构体 / 错误码、lint 与测试结果、部署后检查有没有改。`--since 24h\|3d\|<提交号>`、`--no-run`、`--json` |
| `devkit pull <项目>` | 把项目 GitLab 分组里你能看到的全部仓库扁平地克隆到 ./<项目>/ 并把目录设置好（devkit.yaml、go.work、kit-common/、钩子、只读锁、make tools）；再跑一次就是更新。第一次令牌不唯一或分组名和项目名不同时加 `--gitlab`、`--group` |
| `devkit doctor` | 对照团队版本查看 git、Go、kitex、thriftgo、hz 的状态，并在本机的 Go 落后于同一版本的最新补丁时提醒（补丁版本都是安全修复）。`--fix` 安装缺失的工具，并替换版本不对的生成器 |
| `devkit version` | 报问题时提供版本信息 |

**颜色。** 在终端里 devkit 用颜色标出重点：绿色表示成功，红色表示失败，黄色表示需要你留意的内容（被跳过的文件、有新版本、需要手动处理的事项），加粗是标题，灰色是次要信息（例如 `go mod tidy` 的输出）。输出被重定向、在 CI 里或设置了 `DEVKIT_PLAIN=1` 时是纯文本；`NO_COLOR=1` 只去掉颜色；`CLICOLOR_FORCE=1` 在管道里也保留颜色，比如配合 `less -R`。

常用的 `ngs` 参数：`--set Port=9000`（模板变量）、`--module <路径>`（覆盖 module 路径）、`--skip-common`、`--skip-idl`、`--no-git`。

### 一次更新全部服务

在项目目录下执行 `update`，而不是进到某个服务里：

```
$ cd ~/work/shop && devkit update --check
SERVICE  COMPONENT      INSTALLED  LATEST  FILES  LOCAL CHANGES
game     kitex-service  0.2.0      0.2.1   6      1 modified, 0 missing
user     kitex-service  0.2.1      0.2.1 (up to date)  6  none

$ devkit update
...
3 service(s): 3 updated, 0 already up to date
modified locally, not overwritten; merge the .new copy by hand or rerun with --force:
  game/Makefile
```

"服务"指由 devkit 创建的那些子目录，`idl/` 和 `kit-common/` 不会被碰。某个服务更新失败不会中断其他服务。最后一步（把 `go.mod` 拉到团队版本）失败时（断网、登录过期），文件已经是新版本：`--check` 会说这次更新没有做完，下一次 `devkit update` 会重做这一步。在项目目录下使用 `--force` 时，devkit 会先列出即将被覆盖的、你改过的文件并要求确认（`--yes` 跳过询问）。

### 如何知道一次更新带来了什么

你的配置文件永远不会被改写，所以更新没有办法替你往里面加新的配置项，而是改为告诉你。更新结束后，devkit 会列出你经过的每个版本改了什么，以及你可能需要手动做什么：

```
what changed:
  0.3.0
    - graceful stop: keeps serving after leaving Nacos, configurable drain time, ...

your own files are never rewritten; you may want to:
  * [0.3.0] Optional, in each conf/<env>.yaml (defaults are 3s and 15s) ...
      shutdown:
        deregister_wait: 3s
        drain_timeout: 15s
```

每个服务里的 `conf/README.md` 由 devkit 管理，始终列出该服务当前版本支持的全部配置项及其默认值。

### 全团队统一版本

所有服务使用相同的 Go、Kitex、thriftgo 和 common 库版本。它们只在一个地方决定，也就是服务模板，并由 devkit 强制执行：

- 新建的服务直接使用团队的版本。这些版本不能按服务或按项目单独指定：`--set KitexVersion=...` 以及 `devkit.yaml` 里的 `vars:` 对它们都会被拒绝。
- `devkit update` 会把已有服务拉齐：Makefile 里的生成器版本、Dockerfile 和 CI 里的 Go 镜像、`go.mod` 里的 Kitex 和 common 版本。
- `devkit update --check` 会显示每个服务实际编译用的 Kitex 版本，和团队版本不一致时以黄色标出并列出团队版本。
- 代码生成器每台机器只有一份。`ngs` 和 `devkit doctor --fix` 会替换掉版本不对的 `kitex` 或 `thriftgo`，`make gen` 遇到版本不对的生成器也会拒绝执行，保证所有人生成的代码一致。

同时存在于你自己文件里的值，比如 `Port`，保持创建时的样子。

### `update` 如何处理你的文件

归你所有的文件（`go.mod`、`idl.mk`、`app/*`、`conf/*.yaml`、`handler/*`、`repo/*`、`deps/*`、`README.md`）只创建一次，之后永远不会被碰；`idl.lock` 由 `make gen` 写，`update` 不碰。对于 devkit 管理的文件：

| 你的文件 | `devkit update` | 加 `--force` |
|---------|-----------------|--------------|
| 生成后未改动 | 替换为新版本 | 相同 |
| 被你修改过 | 保持不动，新版本写到旁边的 `<文件>.new` | 替换，你的版本保留为 `<文件>.bak` |
| 被你删除 | 恢复 | 相同 |
| 模板里已不再包含 | 未改动则删除，改过则保留 | 改过的保留为 `.bak` |

### 不会被你误改的文件

在编辑器里打开 Makefile、`cmd/<服务>/main.go`、`kitex_gen/`、`hertz_gen/`、`.idl/` 下的任何文件、hz 生成的 `router/` 文件（`middleware.go` 除外）、`.hz`、`.devkit/manifest.json`、OpenAPI 文档或 `idl.lock`，它会提示**只读**，和 Go 模块缓存里的库一样。这是 `devkit lock` 做的：devkit 写的（`update` 会替换的）文件加上生成器写的一切都去掉了写权限。你自己的代码（`app/`、`handler/`、`repo/`、`conf/*.yaml`、`deps/`、`go.mod`）照常可写。`ngs`、`update` 和 `make gen` 结束时锁上；`make gen` 开始前先解锁，生成器才能覆盖。它是提醒不是墙：`devkit lint` 的 framework-file 规则、pre-push 钩子和 CI 仍然说了算。项目的 `kit-common/` 检出也被锁住：本机每次编译用的就是它（go.work），要改库请去库自己的仓库。`devkit lock --unlock` 恢复可写，`--list` 列出集合。Git 不保存权限位，新 clone 在第一次 `make gen` 时锁上。

## 常见问题

**`"handler" cannot be used as a service name`**
有些名字无法生成可编译的 Go 服务：Go 的关键字和内置标识符（`map`、`type`、`string`、`error`、`new` 等）、`main`、`init`、`internal`、`vendor`、`handler`（与 Kitex 生成的代码内部冲突），以及项目目录已占用的 `idl`、`kit-common`，还有留给项目自己共享代码的 `common`。换一个名字即可，例如 `handler-svc`。

**`you are inside the service ...`**
你在某个服务目录内部执行了 `ngs`。回到项目目录（含 `devkit.yaml` 的那一层）。

**新开终端里 `kitex: command not found`**
按上面的方法加载 env 文件，或执行 `devkit doctor`。

**`go mod tidy` 时出现 `go: module github.com/devkit-infra/devkit-common: ... 404`**
仓库是私有的。取消 `devkit.yaml` 里 `go_private: true` 的注释，并确保 git 能登录 GitHub（SSH key、`gh auth login`，或 `~/.netrc` 里配置 token）。

**`github: GET ...: 404` 或 `401`**
registry 仓库是私有的或配置不对。执行 `devkit config set github_token <token>`，详见下面的维护者部分。

**`API rate limit exceeded`**
匿名访问 GitHub API 每小时限 60 次：`devkit config set github_token <token>`。

## 维护者须知

**仓库。** `devkit`（本 CLI）、`devkit-registry`（`kitex-service` 和 `hertz-service` 两个模板，格式见 [docs/registry.md](docs/registry.md)）、`devkit-common`（每个服务都会 import 的共享 Go 库，在每个项目里检出为 `kit-common/`），以及每个项目一个 IDL 仓库。

**全局配置** 在 `~/.devkit/config.yaml`，由 `install.sh` 写入。隐藏命令 `devkit config show|set` 可以编辑它；每个键也都有对应的环境变量。

| 键 | 环境变量 | 作用 |
|----|----------|------|
| `registry_repo` | `DEVKIT_REGISTRY_REPO` | 模板 registry 的 `owner/repo` |
| `registry_dir` | `DEVKIT_REGISTRY_DIR` | 本地 registry 目录，开发模板时使用 |
| `devkit_repo` | `DEVKIT_REPO` | 发布 devkit 的 `owner/repo`（自更新用） |
| `github_token` | `DEVKIT_GITHUB_TOKEN` | 私有仓库需要；同时解除 API 限流 |
| `github_host` | `DEVKIT_GITHUB_HOST` | GitHub Enterprise 地址，默认 `github.com` |
| `module_prefix`、`idl_repo`、`workspace_dir` | `DEVKIT_MODULE_PREFIX` 等 | `devkit.yaml` 里留空的值在本机的兜底值 |

GitHub token 只会发送给配置的 GitHub 地址；其他服务器上的 IDL 仓库用你自己的 git 凭据 clone。

`devkit.yaml` 另外还支持 `go_private: true`、`component: <名称>`（换用 registry 里的其他组件）和 `vars:`（默认模板变量，如 `NacosAddr`）。

**安装脚本变量：** `GITHUB_TOKEN`（私有仓库）、`GITHUB_REPO`、`REGISTRY_REPO`、`DEVKIT_VERSION`、`INSTALL_DIR`。

**开发与发布**

```sh
make build && make test && make lint
export DEVKIT_REGISTRY_DIR=$PWD/../devkit-registry    # 使用本地模板
```

推送 `vX.Y.Z` tag：GitHub Actions 先在该标签提交上完整运行 `ci.yml`（单测、`go vet`、`govulncheck` 与端到端测试），通过后才在最小写权限下运行 goreleaser 发布 `devkit_<os>_<arch>.tar.gz` 和 `checksums.txt`，供 `install.sh` 和 `self-update` 下载。打 tag 之前仍应先等 `main` 上的 `ci` 变绿，已打的 tag 从不移动。

如果要 fork：GitHub 所有者 `devkit-infra` 出现在 module 路径、`install.sh`、发布配置和默认 registry 里，`scripts/set-org.sh <你的GitHub用户名或组织名>` 可以一次性全部改掉。
