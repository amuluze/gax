# omp 模型配置处理逻辑分析与 gax 对比记录

> 分析日期：2026-12-31（模型发现/能力探测/缓存对比于 2026-12-31 更新）
> omp 对象：`~/.local/bin/omp`（实际指向 `~/Library/Application Support/Tern/omp/bin/omp`，`omp --version` 输出 `omp/19.9.1`）
> gax 对象：本仓库 `master`（基线 `6fae823f35`：已包含模型目录加固 `4f5f16b94c`、模型发现/能力探测/缓存 `a6355c9aa5` 与设置页接入 `08a234b761`）
> 证据来源：
> - 已安装二进制内嵌字符串与命令输出（`omp --version`、`omp --help`、`omp models --help`、`omp config get ... --json`、`omp config list --json`）；
> - 本机实际配置：`~/.omp/agent/config.yml`、`~/.omp/agent/models.yml`、`~/.omp/agent/models.yml.bak.*`、`~/.omp/agent/models.db`；
> - omp 同源公开文档与源码结构（`docs/models.md`、`docs/providers.md`、`docs/settings.md`、`packages/coding-agent/src/config/*.ts`），用于解释二进制中可读到的同一组标识与错误文案；若上游文档晚于 `19.9.1`，以二进制中存在的字段/字符串为准；
> - gax 当前实现与契约：`.docs/architecture.md` §5/§7.1、`.docs/go-kernel.md` §1.2、`sdk/model/catalog.go`、`internal/catalog/`、`internal/providers/`、`internal/coding/`、`internal/ui/catalog_settings.go`。

---

## 1. 结论摘要

1. **omp 是"多来源合成 + 运行时发现 + 角色路由"的模型配置系统**：`models.yml` 只负责 provider/model 定义与覆盖；`config.yml` 负责角色（`modelRoles`）、预设、启停名单、重试回退链等路由策略；`agent.db` 负责登录凭据；`models.db` 负责模型目录缓存、发现结果与思考能力探测结果。
2. **omp 的核心设计是"分层覆盖、容错优先、首匹配可用"**：配置按默认值 → 全局 → 项目 → CLI overlay → 环境变量 → 运行时覆盖逐层深度合并；单个非法模型/覆盖条目会被跳过并告警，解析/模式错误才使该文件不加载；角色支持别名、逗号候选、思考档位后缀与失败回退链。
3. **gax 的核心设计是"严格本地目录 + 显式发现/探测 + 显式确认 + 最小凭据面"**：`~/.gax/models.yml` 是唯一持久模型目录，整文件严格解析（未知键、camelCase、非法语义均拒绝并给行列号），写方法全部走 CAS/原子写/影响令牌；模型发现与能力探测只在显式配置和调用时联网，结果写入独立 JSON 缓存，不回写 `models.yml`；凭据只认环境变量，目标身份由完整 `TargetDescriptor` 哈希为 `TargetID` 并要求显式确认；不做自动模型回退。
4. **两者定位不同，不建议照搬**：omp 的 OAuth/密钥字面量/`!cmd`、角色-回退链、自动后台刷新与推理式能力探测会扩大 gax 的凭据面和自动路由面，与 gax 既有契约（§5.3 不自动切模型、§7.1 环境变量凭据、运行期不热替换 Go 代码）冲突。gax 已借鉴 omp 的**目录缓存/指纹思想、元数据能力探测与显式刷新、校验定位**，并保留严格的本地权威配置与显式确认边界。
5. **gax 已吸收的 omp 式改进**：
   - `4f5f16b94c`：加载与写入共用语义校验；内容未变的 `Reload` 保留 Provider 实例与 `target_generation`；`Reload` 读取失败按契约返回 `LoadError` 并保留上一份可用路由；`ProtocolFactory.New` 在目录文件锁外构造，未采用/被拒实例释放 `ManagedProvider`；预设服务商重复添加自动生成 `-2/-3` 后缀 ID。
   - `a6355c9aa5`：provider 级模型发现（`openai-models-list` / `anthropic-models-list` / `ollama`）、只读元数据能力探测（context / max output / thinking levels）、`<models.yml>.cache.json` 缓存、cache 指纹与 `cacheGen` 冲突复核、发现模型隐藏 tombstone。
   - `08a234b761`：设置页模型列表接入发现刷新按钮、发现状态（未刷新 / 已缓存 / 缓存已过期 / 正在发现）与发现模型行。

---

## 2. omp 模型配置处理逻辑

### 2.1 配置载体与职责边界

| 载体 | 默认路径 | 写入者 | 主要职责 |
|---|---|---|---|
| 全局设置 | `~/.omp/agent/config.yml`（兼容 `config.yaml`，旧 `settings.json` 仅迁移） | `/settings`、`omp config set/reset`、模型 hub | `modelRoles`、`modelPresets`、`modelPreset`、`modelRoleStorage`、`defaultThinkingLevel`、`enabledModels`、`disabledProviders`、`cycleOrder`、`modelProviderOrder`、`retry.*`、`task.agentModelOverrides` 等 |
| 项目设置 | `<cwd>/.omp/config.yml`（旧 `.omp/settings.json` 叠加在下方） | 默认不写；`modelRoleStorage: project` 时仅写 `modelRoles` | 项目级模型角色、启停名单、回退链等；项目配置在权限类规则上不能放宽，可路由但不会扩大 operator 级授权 |
| 模型定义 | `~/.omp/agent/models.yml`（`models.yaml` 兼容；旧 `models.json` 自动迁移） | 手写或模型 hub | `providers` 定义/覆盖、自定义模型、`modelOverrides`、自定义 header、发现配置、图标、图片预算等 |
| 凭据存储 | `~/.omp/agent/agent.db`（SQLite；可加密，支持 OAuth/API key/多账号） | `/login`、`/logout`、`omp auth` | 存储的 OAuth 凭据、登录得到的 API key、其他持久凭据 |
| 模型缓存/探测结果 | `~/.omp/agent/models.db`（SQLite） | ModelRegistry 刷新、端点探测、能力探测 | 各家模型列表缓存、组合目录缓存、端点类型探测、思考能力探测租约 |
| 环境变量/.env | 进程环境；`.env` 加载 | 用户/宿主 | 凭据回退、局部设置覆盖（`PI_SMOL_MODEL`、`PI_PLAN_MODEL`、`OMP_PROFILE` 等） |
| 会话文件 | 会话目录 | 运行时 | 记录会话激活模型、角色编辑（session storage）、预设名与未保存编辑 |
| CLI 一次性覆盖 | 参数/`--config <file>` | 本次启动 | `--model`、`--smol`/`--slow`/`--plan`、`--preset`、`--config`、`--api-key` 等，不持久化 |

**目录/Profile 解析**：
- 默认 profile 的 agent 目录是 `~/.omp/agent`；`PI_CODING_AGENT_DIR` 可重定位默认 profile 的 agent 目录（含 `config.yml`、`models.yml`、`agent.db`）。
- 命名 profile 使用 `~/.omp/profiles/<name>/agent/`，由 `--profile` 或 `OMP_PROFILE` 选择（`PI_PROFILE` 仅兼容回退），隔离设置、认证、会话与缓存。
- `PI_CONFIG_DIR` 可改配置根目录名；显式传给 `ModelRegistry` 的 `.json`/`.jsonc` 路径也仍支持。

### 2.2 `config.yml` 分层与合并规则

**优先级**（由低到高）：

1. 内置默认值
2. 全局 `config.yml`（或已存在的 `config.yaml`）
3. 项目 `.omp/config.yml`（旧 `.omp/settings.json` 在前）
4. `--config <file>` overlay（可重复；缺失/非法/非映射是硬错误，不静默回退）
5. Setting 级环境变量（声明了 env 的设置）
6. 运行时覆盖（CLI flags、SDK overrides、会话级写入等）

**合并语义**：
- 对象深度合并；标量与多数数组（含 `disabledProviders`、`enabledModels`、`cycleOrder`）整体替换。
- `bash.patterns` / `bashInterceptor.patterns` / `toolInterceptor.rules` 的项目/overlay 条目前置拼接；`enabledExtensions` / `disabledExtensions` 的更高层条目后置追加。
- 显式 `null` 视为未设置（回退默认/下层），项目 `modelRoles` 的 `null` 例外：清除的项目角色回退到全局角色。
- 命名 `modelPresets` 整块解析，不跨层深度合并：高层同名预设整体替换低层；`--config`/运行时 `null` 可隐藏下层预设；项目预设 `null` 被忽略。
- 会话级 `modelRoleStorage: session` 的角色/预设编辑记录在会话文件，不写配置；`project` 模式只把角色更改写入 `<cwd>/.omp/config.yml`。
- 主配置文件支持外部 watcher 与 debounce 重载：某层解析/校验失败时保留该层上次有效值并告警，其他有效层继续刷新；路由变化对后续子代理启动与回退决策生效，不重启已运行子代理、不切换健康活动会话的模型。

**路径作用域数组**：`enabledModels`、`disabledProviders` 除裸字符串外支持 `{path, models|providers|values}` 或 `pathPrefixes` 形式，按当前工作目录等于/位于该路径下生效；裸条目全局生效。路径相对 `cwd`/`~` 解析。

### 2.3 `models.yml` 结构、字段与覆盖语义

`providers` 是以 provider id 为键的映射（不是列表）：

```yaml
providers:
  <provider-id>:
    # provider 级配置
```

**根键**：
- `providers`：provider 映射。
- `fallbackImageCountBudget`：未命中 catalog 规则的主机单请求图片数上限（默认 5，可 `off`）。
- `providerIcons`：provider 图标映射（图标名 / `provider:<id>` / 图片文件），放在 `providers` 外以兼容旧版本忽略未知根键。
- 当前 schema 不拒绝未知根键。

**Provider 级常见字段**：
- 连接/协议：`baseUrl`、`api`（`openai-completions`、`openai-responses`、`openai-codex-responses`、`azure-openai-responses`、`anthropic-messages`、`bedrock-converse-stream`、`google-generative-ai`、`google-vertex` 等）、`type`（服务引擎/网关类型，默认 `api`= `openai-completions`）、`transport: pi-native`。
- 认证：`apiKey`、`headers`、`authHeader`、`auth`（`apiKey` 默认 / `none` / `oauth`）。
- 兼容与请求：`compat`、`disableStrictTools`、`remoteCompaction`、`guardrail*`、`requestMetadata`、`imageInputDecoder`、`imageCountBudget`、`snapcompactShape`、`tokenizer`、`omitMaxOutputTokens`、`sideTurnCache`、`preferWebsockets`、`compactionModel`、`contextPromotionTarget` 等。
- 目录/发现：`discovery`（`ollama`、`llama.cpp`、`lm-studio`、`litellm`、`openrouter`、`openai-models-list`、`proxy`、`apple-foundation-models`）、`modelOverrides`、`models`。
- 字段 `baseUrl` 作用域：对自定义模型继承；对内置模型的 provider `baseUrl` 只在有效 API/模型集合范围内生效；`transport: pi-native` 则整体走网关。

**模型条目字段**：
- 标识：`id`（必填非空）、`name`（省略默认 `id`）、`api`、`kind`。
- 能力：`reasoning`、`thinking`（`mode`=`effort|budget|google-level|anthropic-adaptive|anthropic-budget-effort`、`efforts`、`defaultLevel`、`effortMap`、`supportsDisplay`、`requiresEffort`）、`input`（text/image/...）、`imageInputDecoder`、`imageCountBudget`、`supportsTools`。
- 限制：`contextWindow`、`maxContextWindow`、`maxTokens`、`omitMaxOutputTokens`。
- 计价/缓存：`cost`（input/output/cacheRead/cacheWrite）、`promptCache`、`remoteCompaction`。
- 路由/兼容：`headers`、`compat`、`baseUrl`、`contextPromotionTarget`、`compactionModel`、`voice`、`speechFormats` 等。
- 自定义模型未填 `contextWindow`/`maxTokens` 时由 catalog 参考行或本地默认（128000 / 16384）补齐（与内置/发现模型合并后确定）。

**`modelOverrides`**：
- 键可为精确模型 ID，也可含 `*` 通配（匹配任意字符，包括 `/`，如 `gpt-6*`、`*/gpt-6*`）。
- 所有匹配键按文件顺序先叠加，最后叠加精确键。
- `compat`、`headers`、`cost`、`promptCache`、`remoteCompaction` 按字段合并；其他字段（含 `thinking`）整体替换。
- 覆盖目标包括内置模型、发现模型与自有模型；显式覆盖在目录刷新/发现之后重新施加，保持用户配置优先。

**`compat`**：
- 很宽的处理/兼容字段面（请求整形、推理/思考方言、工具/消息归一、图片处理、网关路由 `openRouterRouting`/`vercelGatewayRouting`/`extraBody`、`whenThinking` 等）。
- `compat` 块未知键产生**非致命警告**并保留原值（前向兼容），不会使文件失败；已知键集合来自 schema 与运行时 wire axes。
- provider 级 `compat` 是基线；模型级 `compat` 深度合并在其上（嵌套 routing/extraBody/whenThinking 继续合并）。

**校验与容错**：
- 完整自定义 provider（`models` 非空）要求：`baseUrl`；`apiKey`（除非 `auth: none` 或 `auth: oauth`）；`api`（provider 级或每个模型级；`type` 会默认出 `openai-completions`）。
- 仅覆盖 provider（`models` 缺失/为空）至少要有以下之一：`baseUrl`、`apiKey`、`auth: none`、`headers`、`compat`、`disableStrictTools: true`、`guardrailIdentifier`、`remoteCompaction`、`requestMetadata`、非空 `modelOverrides`、`discovery`。
- `discovery` 要求 provider 级 `api`/`type`（`proxy` 例外，按模型端自动识别）；`type` 与 `discovery.type` 推导冲突报错。
- 模型检查：`id` 必填非空； `name`/`baseUrl`/`contextPromotionTarget`/`compactionModel` 等提供时必须非空；`contextWindow`/`maxTokens` 提供时为正；`maxContextWindow` 为正且不小于 `contextWindow`；`compat` 中 `reasoningDisableMode` 等枚举未知值会就近纠正/忽略并警告，而不是整文件失败。
- 图片 `input` 中不认识的 modality 被忽略并报告；空列表则移除该键让目录默认生效。
- **条目级容错**：一个声明模型、一个模型覆盖、或 provider 自身字段校验失败时只跳过该条目/该 provider，并给出带 owner/路径的警告；**文件级解析/模式失败**则不加载任何内容。错误输出会点名每个被跳过条目（`omp models` 在 `Warning: models.yml validation failed` 下打印）。
- 文件级 schema 读取与迁移：`models.yml` 不存在而 `models.yaml` 存在时读后者；两者都不存在而存在 `models.json` 时做一次 JSON→YAML 迁移（原子写、0600 权限、每进程一次）。

### 2.4 凭据模型与解析顺序

**请求时的 API key 解析顺序**（首匹配）：

1. 运行时覆盖（`--api-key` 等，不持久化）
2. `models.yml` 的 provider `apiKey`（配置覆盖）
3. 存储的 OAuth 凭据（必要时刷新；同 provider 多账号可排序轮换）
4. 登录得到的存储 API key
5. 扩展注册的配置回退（extension provider 的 `apiKey` reference；ranked 在 OAuth/login 之后）
6. provider 环境变量（含 `.env` 载入值；如 `OPENAI_API_KEY`、`ANTHROPIC_API_KEY`，各 provider 有各自映射）
7. 其他存储 API key（如 broker 迁移 key，最后兜底）

**`models.yml` `apiKey` 语法**：
- 先当作**环境变量名**：若该精确大小写变量存在且值非空，使用其值；
- 否则把字符串本身当**字面量 key**；
- 以 `!` 开头时作为 **shell 命令**执行，取 stdout trim 值；命令异步执行（10 秒超时），失败/空输出解析为"无值"而不落入字面量回退；成功命令输出进程内缓存，并发请求共享 in-flight，失败退避 30 秒；`omp models ls/find` 等只读查看/列目录不执行命令，只有请求或 `omp models refresh` 等需要时执行；
- `headers` 值同样支持 `!` 命令凭据；
- 若 `authHeader: true` 且 provider 有 `apiKey`，为模型注入 `Authorization: Bearer <resolved-key>`。

**Keyless / 可用性**：
- `auth: none`、隐式本地 provider（Ollama/llama.cpp/LM Studio/Apple 等）以及保存为 keyless 的 optional-key 登录可以在无凭据时可用。
- 可用性判定是**快速配置检查**：先排除 `disabledProviders`（禁用优先于凭据），再要求 keyless 或已配置凭据来源；不会执行 `!cmd`，也不会刷新 OAuth token，因此"看起来可用但请求时失败"是允许的状态。
- `AuthResolver` 级别的密钥值只在适配器内存使用，不进公开模型/日志；错误消息按密钥串脱敏兜底。

**`.env` 载入顺序**（同名变量首个非空值生效）：进程已有非空环境变量 → `<project>/.env` → active agent 目录 `.env`（默认 `~/.omp/agent/.env`） → 配置根目录 `.env`（默认 `~/.omp/.env`） → `~/.env`。变量名须符合 `[A-Za-z_][A-Za-z0-9_]*`，含 NUL 的值丢弃，`OMP_` 变量同时映射到 `PI_` 名称。

### 2.5 模型目录合成、缓存与发现

**Registry 组合顺序**（启动加载配置与缓存元数据，不等待所有端点）：

1. 加载 `models.yml` / `models.yaml`（provider 覆盖、自定义模型、`modelOverrides`、发现配置）。
2. 加载内置 bundled catalog（`@oh-my-pi/pi-catalog`），应用 provider 覆盖、上下文策略等。
3. 合并 cached 与 runtime-discovered 行；权威 provider 发现可整体替换该 provider 的 bundled chat roster。
4. 合并配置的自定义 `models`，再合并扩展注册模型：
   - 同 `provider + id`：替换 transport 元数据并 patch 已定义字段；
   - 否则追加模型，缺失元数据从 bundled reference 或本地默认补齐。
5. 折叠 effort-tier 变体、应用 `modelOverrides`、选择 extended window（`maxContextWindow`）。
6. 应用 Bedrock provider 字段、运行时 provider 覆盖、发现 wire policy、扩展 OAuth 投影。

后台发现重复该合并，但**自定义配置与 modelOverrides 始终最后重施**，保证显式用户配置不被发现结果覆盖。

**`models.db` 缓存与探测状态**（安装实例 schema 实测）：

| 表 | 作用 |
|---|---|
| `model_cache` | 按 `(provider_id, materialization_policy)` 缓存模型列表 payload、版本、`updated_at`、`authoritative`、`static_fingerprint`、header 省略/恢复元数据、`models_hash`（trigger 在 models 更新且 hash 未变时清空 hash） |
| `model_cache_refresh` | 每 provider 的载荷更新时间、刷新时间、authoritative |
| `model_cache_freshness` | 按 provider + materialization policy 的新鲜度/权威状态 |
| `composed_catalog` | 组合目录单槽缓存：inputs、创建/过期时间、checksum、payload |
| `thinking_capability` | 按 `(provider, api, endpoint, wire model id)` 缓存思考能力探测结果 |
| `endpoint_type_detection` | 按 `(provider, base_url)` 缓存端点引擎/网关类型探测 |
| `local_model_discovery_probe` | 本地模型探测租约/过期时间，防并发重复探测 |

实测本机 `models.db`：`model_cache` 124 行、42 个不同 provider id（同一 provider 可因 materialization policy 多个缓存行）、`composed_catalog` / `thinking_capability` / `endpoint_type_detection` 当前均为 0 行（尚无在线刷新/探测落地）。

**缓存策略**：
- materialization policy 包含应用版本、builder 版本、编译规则 hash；不兼容行整体失效。
- 默认模型缓存 TTL 2 小时（个别 provider 可覆盖）；非权威快照 5 分钟重试间隔；共享 catalog 刷新（stencil 目录）只做增量添加，不删除 bundled 行。
- 缓存命中时，若新鲜权威缓存匹配且请求头无未解析值，可跳过完整合并。
- `static_fingerprint` 对当前静态切片与合并策略计算；改变时重算，不持久化在数组上。

**内置/隐式本地发现**：
- `ollama`、`llama.cpp`、`lm-studio` 未在 `models.yml` 显式配置且未被 `disabledProviders` 禁用时自动作为隐式 provider；有默认 base URL 环境变量覆盖；
- `apple` 在 Apple Silicon macOS 上探测 in-process Foundation Models bridge，只有可用时才提供 `apple/on-device`，且不会自动选为默认；
- 自定义 provider 的 `type`/`discovery.type`/provider 名可推导引擎类型；无法确定时，在线刷新会发只读 GET 指纹探测（`/models` + 引擎特征路由，3 秒超时）并按 provider+baseUrl 缓存 7 天/无匹配 1 天；
- 未验证思考能力的 reasoning 模型会在首次需要时做小型能力探测（固定算术问题，不携带用户会话/工具），结果按 provider/api/endpoint/wire model 缓存（成功 30 天、无能力 1 天、失败/超时 30 分钟），显式 `reasoning`/`compat` 设置优先。

**模型身份**：
- Registry 保留具体 `provider` + `id` 二元身份，选择器用 `provider/modelId`；模型 `Model` 对象包含最终生效的 `api`、`baseUrl`、模型 id、名称、上下文/输出限制、推理/thinking 能力、输入 modality、计价、headers、compat、auth 元数据等。
- 扩展可注册 provider/model/stream handler/OAuth 等；运行时注册的模型定义可替换同名 YAML 模型定义。

### 2.6 模型选择、角色、预设与回退

#### 选择器解析

- 支持：精确 `provider/modelId`、精确裸 model id（按偏好推 provider）、裸 id 模糊/子串匹配、glob（`--models`、`enabledModels`）、`:thinkingLevel` 后缀（`off|minimal|low|medium|high|xhigh|max|persistent|auto|inherit`）、`:speed` 后缀（`fast|ultrafast|slow|std`，位于 thinking 后缀前/后）、`@upstream` 路由后缀（OpenRouter/Vercel Gateway）。
- `:max` 等可能与真实模型 id 后缀重叠：解析器先做字面模型 id 匹配，再解释为思考后缀。
- `provider/modelId` 已知 provider 时在精确阶段停止，不会回退到相似兄弟 id；未命中报 `Model "…" not found` 并给近似候选。
- 裸 id 多 provider 命中偏好：最近使用变体 → `modelProviderOrder` 设置 → 内置 provider 优先级 → 最近使用 provider → registry 顺序。

#### 初始模型选择优先级

1. 显式 CLI `--model`
2. 有模型作用域（`--models` 或 `enabledModels`）且非恢复会话时：作用域内配置的 `default` 角色 → 否则作用域首个模型；空作用域/尚未解析时等扩展注册后再试；`enabledModels` 内仍不解析则落回 provider 默认但受 scope 限制
3. 保存的默认 provider/model
4. provider 已知默认模型（可用模型中）
5. 第一个可用模型

自动回退优先限制到有具体凭据的 provider（含 keyless 本地），ambient AWS/Vertex 凭证哨兵不会挤掉显式凭据 provider。

#### 角色（`modelRoles`）

- 内置 chat 角色：`default`、`smol`、`slow`、`vision`、`plan`、`commit`、`tiny`、`memory`、`task`、`advisor`、`widget`；模型种类角色：`image`、`web`、`speech`、`dictation`、`judge`。
- 角色值可为：精确 selector、逗号分隔的有序候选（取首个可用）、`@role` 别名（`*`=`@default`）、带 thinking 后缀的 selector。
- 未设置时：`tiny`→`@smol`，`memory`→`@tiny`，`widget`→`@smol`，`smol`/`slow` 在存在显式 `default` 时继承 `default` 再落到内置优先级；`advisor` 使用显式 `slow` 否则自身强模型链，不继承活动会话模型。
- 角色编辑存储位置由 `modelRoleStorage` 决定（global/project/session）；CLI `--model`/`--smol`/`--slow`/`--plan` 与 `PI_*_MODEL` 环境变量可临时覆盖角色。
- `task.agentModelOverrides.<agent-name>` 可按子代理覆盖模型。

#### 模型预设（`modelPresets`）

- 命名快照：`{ modelRoles: {...}, defaultThinkingLevel? }`；`/modelpreset save/switch/clear/list/delete` 或模型 hub 管理。
- 会话记录所在预设名与未保存编辑；预设定义变化实时作用于所有该预设会话。预设中未列出的角色继续来自配置，`null` 角色表示显式取消（覆盖配置）。
- `--preset <name>` 让本次启动使用预设；`--model`/`--smol`/`--slow`/`--plan` 仍可覆盖对应角色；显式 `--thinking` 或选择器尾部档位优先于预设 `defaultThinkingLevel`。
- 多层同名预设整体取高层，不合并；项目预设可路由但不扩大 per-call model grants；`modelRoleStorage: session` 时角色编辑仅留在会话文件。

#### 重试回退链（`retry.fallbackChains`）

- 默认 `retry.modelFallback: true`、`retry.maxRetries: 10`、`retry.baseDelayMs: 500`、`retry.maxDelayMs: 300000`（本机实测有效值）。
- `fallbackChains` 的键匹配优先级：精确 `provider/model-id` 键 → `provider/*` 通配 → 当前角色链 → `default` 链。多个角色指向同一模型时以活动会话角色优先，`default` 优于其他匹配 chat 角色。
- 键也可以 `provider/prefix/*` 形式匹配某 provider 下带前缀模型；作为**条目**时：`provider/*` 保留失败模型 id 只换 provider，`provider/prefix/*` 按前缀替换裸模型 id。
- 角色未配置链时，模型种类角色有内置优先级链，`[]` 显式表示无回退；`default` 链不替换模型种类角色自身链。
- `fallbackOn`：`any`（所有 provider 错误） / `usage-limit`（仅额度/用量限制） / `except-usage-limit`；`fallbackRevertPolicy`：`cooldown-expiry`（主模型冷却恢复后回切） / `never`；`retry.rateLimitWalksChain`、`retry.usageAwareFallback`、`retry.waitForUsageReset` 等控制额度场景。
- 未配置/凭据不可用的条目会被跳过；启动时对非法键/未知模型/未知 provider wildcard 报配置警告。
- 上下文溢出另有独立的 `contextPromotion`（需显式 `contextPromotionTarget`，要求目标 model 可用、不同、上下文严格更大且可解析凭据；与 `retry.fallbackChains` 独立）。

---

## 3. gax 模型配置处理逻辑（当前实现）

### 3.1 配置载体与生命周期

| 项目 | gax 当前实现 |
|---|---|
| 唯一模型目录文件 | `~/.gax/models.yml`（默认）；可由 `Options.ModelsFile` 或 `DataDir` 重定向。缺失文件合法空目录，不自动创建 |
| 模型发现配置 | provider 可选 `discovery` 字段：`""` / `openai-models-list` / `anthropic-models-list` / `ollama`；`demo` 禁止配置；写入/加载共用校验，更新时空值保留原值、非空覆盖 |
| 发现/能力缓存 | 独立 JSON 文件 `<models.yml>.cache.json`（可用 `catalog.Config.CachePath` 重定向，sdk 默认取当前 `ModelsFile` 派生路径）；不修改 `models.yml`；加载时忽略损坏缓存 |
| 发现/探测 API | `Catalog.RefreshDiscovery(ctx, providerID)`（providerID 空表示刷新全部发现配置 provider）与 `Catalog.ProbeCapabilities(ctx, providerID, modelID)`；`OfflineDemo` 目录返回 `ErrDiscoveryUnavailable`，不触盘不出网 |
| 全局配置 | 仅项目 `.gax/config.yml` 两键（`approval_floor`、`deny_paths`）；尚无 `~/.gax/config.yml` 通用设置层 |
| 目录实现 | `internal/catalog`，通过 `Runtime.Providers()` 暴露 `model.Catalog`（`sdk/model/catalog.go`） |
| 目录文件结构 | `version: 1`、`default_model{provider,model}`（可空）、`providers` 列表（`id/name/api_type/endpoint/env_var/enabled/target_generation/models`）；模型字段 `model_id/name/context_window/max_output/thinking_levels?` |
| 解析器 | `internal/catalog/yaml.go` 用 `yaml.Node` 手工遍历：严格拒绝未知键、camelCase、重复键、非 `!!int`/`!!bool` 标量、多文档；错误带 `Line/Column` |
| 语义校验 | `internal/catalog/write.go:21`/`:55` 共享 `providerSpecIssue`/`modelSpecIssue`；加载与 `SaveProvider`/`SaveModel` 一致校验 provider id 正则、非空名称/`api_type`、http(s) endpoint、demo 禁止 endpoint/env_var、env_var 正则、model_id、正整数 limit 及 `max_output <= context_window` |
| 错误处理 | 任一解析/语义错误使整份目录进入 `LoadError`，`View` 返回空 `Providers`；所有写方法拒绝（`ErrCatalogCorrupt`）且不覆盖原文件；`Reload` 返回 `(view, nil)` |
| 写入 | `SaveProvider`/`SetProviderEnabled`/`RemoveProvider`/`SaveModel`/`RemoveModel`/`SetDefaultModel`：临时文件 + fsync + rename + 目录 fsync，0600 权限、父目录 0700；`expectedRevision`/`ImpactToken` CAS；外部文件指纹变化返回 `ErrCatalogConflict` |
| 锁与发布 | 规范化路径的进程内信号量 + 跨进程 `<ModelsFile>.lock` flock；`commitWrite` 两阶段（锁内校验/序列化 → 锁外构造 `ProtocolFactory.New` 绑定 → 锁内复核指纹/revision 后提交）；未采用/被拒工厂实例释放 `ManagedProvider` |
| Reload | `internal/catalog/catalog.go:291`：指纹未变时保留现有 provider 实例与 `target_generation`，只升 Revision 并发布；变化时锁外建候选绑定后复核提交；读取/解析失败保留上一份可用路由快照并置 `LoadError` |
| 全局默认 | `default_model` 存于 models.yml；`SetDefaultModel` 校验 provider 存在、启用且 `KeyState != KeyMissing`；停用/删除命中默认时同一次原子写清空 |
| 影响预查 | `Impact(ModelRef)` 返回去重会话数、标题样本、`DefaultAffected` 与 HMAC `ImpactToken`（绑定 ref、revision、磁盘指纹、排序 SessionID 集合、默认选择）；删除用 token 不用 revision |
| 路由/会话 | `sdk` 构造 `Catalog` 并注入 `ResolveModel`、`ModelLimits`、`ReloadModels`；会话 `Meta` 持久化模型/Thinking/审批选择；`Snapshot.Model`、`TargetID`/`TargetConfirmed` 驱动发送前确认；`OpenOptions.Model` 先按第一个 `/` 拆 `provider/model`，再 Meta，再全局默认 |

### 3.2 目标身份、确认与协议绑定

- 每个模型的目标描述为 `model.TargetDescriptor{Provider, Model, Protocol, Endpoint, CredentialSource, Generation}`。
- `model.ComputeTargetID` 对完整描述做 SHA-256，生成 `provider/model@hash`；endpoint、协议、凭据来源、`target_generation` 或模型变化都会改变 `TargetID`。
- 只有内建 `demo` 目标免确认；其他网络目标首次发送/目标变化后必须由用户显式确认（`ConfirmTarget` 或 `SetModel` 带匹配 `TargetID`），否则以 `target_unconfirmed` 失败且零网络发送。
- 协议工厂（`ProtocolFactory.New`）在构造时逐模型核对 `Provider/Protocol/Endpoint/CredentialSource/Generation` 与目录预期一致，不一致的目标不进入绑定表；`Options.Providers` 可借入绑定并按同样规则核对，不匹配不覆盖。工厂实例由 `providerLease` 引用计数，替换/关闭时等在途 `Generate` 返回后再 `ManagedProvider.Close`。
- 摘要目标可独立于主目标（`OpenOptions.SummaryModel`），单独确认 `SummaryTargetID`，未确认不发送摘要且不回退。

### 3.3 凭据与可用性

- 当前只支持环境变量凭据：`ProviderSpec.EnvVar` 存变量名；默认环境变量 `AuthResolver` 在请求时读取 `env:<VAR>`；空串或 `demo` 表示无需密钥。
- `KeyState` 三态：`not_required` / `set` / `missing`，`View` 生成时只检查 `os.LookupEnv` 非空，不含密钥原值。
- `TestConnection` 前置拦截：无模型、服务商停用、缺密钥、绑定不匹配时不调用 Provider、不发起请求（`InvokedProvider=false`、`Attempts=0`），返回脱敏原因；正常测试用固定 `ping`、`Thinking=off`、无工具、无会话历史，15 秒超时、`MaxAttempts=1`、占用 Runtime 模型并发信号量。

### 3.4 预设与 UI 交互

- `Catalog.Presets()` 返回静态预设表（官方 API / 网关 / 本地 / 离线 / 自定义分组，含建议 providerID、API 类型、默认 Endpoint、密钥变量、候选模型、是否锁定 API 类型），不联网拉取。
- 设置页模型目录由 `internal/ui/catalog_settings.go` 驱动：添加/编辑服务商、添加模型、启停、默认单选、移除影响确认、连接测试；`SubmitProviderForm` 对预设添加用当前目录生成唯一后缀 ID（`anthropic-2`…），不覆盖已有服务商。
- 模型设置不暴露 `thinking_levels`；模型 ID 允许包含 `/`，服务商 ID 由正则限制不含 `/`。

### 3.5 模型发现、能力探测与缓存（gax 实现）

**发现配置与触发**：
- `ProviderSpec.Discovery` 进入 `models.yml` 严格 schema 与 `ProviderSpec`/`ProviderSpecIssue` 校验；provider 指纹由 id、APIType、规范化 endpoint、env_var、discovery 组成，不包含密钥、模型列表或 `target_generation`。
- 入口是显式 API 调用 `Catalog.RefreshDiscovery(ctx, providerID)`；`providerID == ""` 时串行刷新所有配置了 discovery 的 provider。设置页在已配置发现的服务商展开操作行提供 `refresh-discovery-<id>` 按钮（`sparkles`），无自动后台刷新。
- 每次刷新默认 `15s` 请求超时、响应上限 8 MiB；单次刷新最多对 64 个模型做详情探测，避免大列表放大请求数。刷新不覆盖 `models.yml`，只有缓存写入。

**支持的发现源**：
| `discovery` 值 | 请求 | 认证/备注 |
|---|---|---|
| `openai-models-list` | `GET <endpoint base>/models`（endpoint 尾 `/chat/completions` 时回退到 `/v1` 或根再拼 `/models`） | OpenAI 兼容 `Authorization: Bearer`；解析 `{data:[...]}` 或数组；模型元数据可直接来自 list 行 |
| `anthropic-models-list` | `GET <endpoint>/v1/models`（尾 `/messages` 去尾） | `x-api-key` + `anthropic-version: 2023-06-01`；支持 `has_more`/`last_id` + `after_id` 分页，最多 20 页 / 2000 条模型 |
| `ollama` | `GET <base>/api/tags` 后逐个 `POST <base>/api/show`（`{"model":"<id>"}`） | 默认 keyless；解析 `model_info.*context_length` 与 `capabilities`（含 `thinking` 时补全档位） |

- 统一通过注入的 `AuthResolver` 解析凭据；未注入时按 `env:<VAR>` 读取，服务商被停用或环境变量缺失时不发网络请求。
- 发现行解析：模型 id 取 `id`/`name`/`model`，过滤空值、重复、首尾空白与控制字符；name 取 `name`/`display_name`；未知/缺省 context 与 max output 用默认 `128000` / `8192`（max 不大于 context）。发现结果按模型 id 排序，便于稳定缓存与视图。

**能力探测（元数据只读）**：
- `Catalog.ProbeCapabilities(ctx, providerID, modelID)` 只发 HTTP 元数据读取，不发 `Generate` / 推理请求，不消耗 token、不携带用户会话、工具或附件：
  - OpenAI 兼容：`GET <base>/models/<id>`；Anthropic：`GET <base>/v1/models/<id>`；Ollama：`POST /api/show`。
- 解析字段包括 `context_window` / `context_length` / `max_model_len` / `max_input_tokens`、`max_output` / `max_tokens` / `max_completion_tokens`、`limits.max_input_tokens + max_output_tokens`、`thinking_levels` / `supported_reasoning_levels` / `reasoning_levels` / `reasoning_efforts`、`capabilities:["thinking","reasoning"]`、`reasoning: true` 以及 Ollama `model_info` 中的 `*.context_length`。
- 档位归一化到 gax 支持的 `off|low|medium|high`（`minimal→low`、`xhigh/max→high`）；`ProbeCapabilities` 结果带 `Source="probe"` 与 `ProbedAt`。
- 合并优先级：显式 `models.yml` 模型 > 发现/探针元数据 > 默认值。显式模型的 context/max 不被探测覆盖，仅在 `ThinkingLevels` 为空时补齐；发现模型由探测结果更新 context/max/thinking；`RefreshDiscovery` 对每个发现模型做 best-effort 探测，探测失败保留 list 行元数据与默认值。
- 响应解析失败/超时/非 2xx 统一脱敏为 `ErrDiscoveryUnavailable` / `ErrDiscoveryFailed`，不返回原始响应正文、密钥或认证头内容。

**缓存与状态**：
- `<models.yml>.cache.json` 为版本 1 JSON：`providers.<providerID>` 保存 `fingerprint`、`discovery_type`、`fetched_at`、`expires_at`、`models`、`capabilities`、`hidden`（发现模型删除 tombstone）。
- 写入使用与 `models.yml` 相同的原子写路径（临时文件 + fsync + rename，0600），由目录文件锁串行化；缓存损坏/版本不符/读取失败静默视为空缓存，不触发 `LoadError`，不影响 `models.yml` 读取与写入。
- 缓存按 provider 指纹失效：endpoint、API 类型、env_var 或 discovery 变化后旧缓存不参与有效视图；同一指纹的缓存可在进程重启后直接恢复发现模型与探测过的 `ThinkingLevels`。
- `CatalogView` 为配置了 discovery 的 provider 返回 `DiscoveryStatus{Type, Cached, Stale, FetchedAt, ExpiresAt}`；默认发现 TTL 24 小时，过期后仍使用缓存但标记 `Stale`，等待显式刷新。
- `RemoveModel` 对仅存在于发现结果的模型写入 `hidden` tombstone 并从有效绑定/视图移除；后续刷新保留 tombstone；显式 `SaveModel` 可重新加入同名模型（显式覆盖优先）。
- `cacheGen` 参与目录写/Reload 的两阶段复核：发现、探测、隐藏写入与模型配置写并发时，过期候选 lease 会被释放并返回 `ErrCatalogConflict`，避免路由绑定与缓存错配。
- 有效模型 overlay 接入 `View`、`ModelLimits`、`ResolveBinding`、`TestConnection`、`SetDefaultModel`；发现成功或隐藏模型后重建 provider bindings，能力探测只更新元数据并推进 Revision，不重建 bindings。
- 设置页 `CatalogState` 增加 `DiscoverySig` 与 `RefreshDiscovery(providerID)`（按 provider 防重入、60 秒超时、应用返回 View），展示「正在发现模型… / 模型发现未刷新 / 模型发现已缓存 / 模型发现缓存已过期」；发现模型直接进入既有模型表、默认单选、删除与连接测试流程。

### 3.6 当前明确不做 / 契约边界

- 不做自动跨模型回退（`architecture.md` §5.3：配额/认证/模型不可用只报告并提示改选，不自动切未授权模型；切换只改会话，不改全局默认）。
- 凭据首批只支持环境变量（无 OAuth/Keychain/密钥字面量/命令解析）；项目 `.gax/config.yml` 只有审批/拒绝路径两键，不提供模型目录覆盖。
- 模型发现目前**不是自动后台刷新**：启动/Reload 只读缓存，联网刷新由 `RefreshDiscovery` 或设置页按钮触发；不做内置 catalog 合并、本地引擎自动探测、端点指纹类型探测或推理式思考能力探测；未注册 `api_type` 的条目可列出但不可路由。
- 运行期不热替换 Go 扩展代码；`Reload` 只重建 Provider 路由快照。

---

## 4. 逐维度对比

| 维度 | omp | gax | 评价 / 差距 |
|---|---|---|---|
| 配置载体 | `config.yml`（设置/角色/回退/预设）+ `models.yml`（provider/model 定义）+ `agent.db`（凭据）+ `models.db`（目录/探测缓存）+ 项目层 + overlay | `models.yml`（全部 provider/model/默认 + provider `discovery`）+ `<models.yml>.cache.json`（发现/能力缓存）+ 会话 `state.json`（会话模型/Thinking）+ 项目 `.gax/config.yml`（仅权限两键） | gax 仍是单一只读权威目录并新增独立 JSON 缓存；缺少 omp 式独立设置层、项目模型层与 SQLite 多源缓存层 |
| 分层/优先级 | 默认 → 全局 → 项目 → `--config` → env → runtime；对象深合并、数组替换；显式 null 语义；项目权限不可放宽 | 项目配置只收紧权限；模型仅单一文件 + 会话覆盖；无全局 config 层 | omp 的"项目可路由但不扩大授权"可直接借鉴到未来 gax 配置层 |
| 文件格式 | provider 映射（key=ID）；model 列表 + `modelOverrides` 通配；大量可选字段与 `compat`；未知根键允许 | provider 列表（含 ID 字段）+ 内嵌 models 列表；严格白名单字段；camelCase 拒绝 | gax 更严格但 schema 表达能力有限；omp 的覆盖模型适合大规模内置目录，gax 目前靠内置预设 |
| 校验粒度 | 条目级跳过 + 警告；文件级解析/模式失败才不加载；未知 compat 宽容警告；错误带 owner/路径 | 整文件严格拒绝；未知键/类型/语义错误均为 `LoadError`；行列号定位；写路径一致校验 | gax 的行为对用户更可预测、不会静默忽略配置，但单条错误会阻塞整份目录；omp 容错更适合多来源合成 |
| provider/model 定义 | 支持内置 + 自定义 + 发现 + 扩展；`api` 细粒度；`baseUrl` 可按模型覆盖；`type`/`discovery` 推导；多 API 家族与 runner kind | `anthropic` / `openai-compatible` / `demo` 或 `ProtocolFactory`；provider 级 `discovery` 支持 OpenAI 兼容 / Anthropic / Ollama；endpoint 固定 provider 级；model 字段含 context/max/thinking_levels | gax 已支持 provider 级显式发现与元数据探测，但缺少内置 catalog 合并、模型级 baseUrl、`compat`/多 API 家族、runner kind 等能力 |
| 覆盖/二次配置 | `modelOverrides` 精确+通配分层，按字段合并/整字段替换；目录发现后重施 | 无内置 catalog，故无 overlay；预设仅提供候选模型与表单预填 | 若 gax 未来引入内置模型目录，应直接采用"显式覆盖最后重施"规则 |
| 凭据来源 | 运行时 → models.yml 字面量/env/`!cmd` → OAuth → login key → env → 存储 key；`authHeader`；keyless；`.env` 多级 | 仅环境变量名；`KeyState` 只读 env；demo 无需密钥；AuthResolver 可注入但默认 env | gax 最小凭据面符合当前安全契约；omp 的 `!cmd` 延迟解析/no-exec-view 设计值得未来 OAuth/命令凭据阶段借鉴 |
| 凭据状态与可用性 | 可用性先看 disabledProviders，再看 keyless/凭据存在；不执行命令/不刷新 token；"存在但请求失败"分离 | `KeyState` + `Enabled`；`TestConnection`/`ResolveBinding` 分别检查；Binding 检查 endpoint/协议/凭据来源/代次一致 | gax 的绑定校验更严格；可借鉴 omp 把"配置存在性"与"请求时解析"明确分开的已有原则 |
| 目录来源 | bundled + models.yml + cache + runtime discovery + extension；模型缓存/组合目录/探测结果 SQLite 持久化 | `models.yml` 显式模型 + 显式触发 provider 发现 + `models.yml.cache.json` 发现/能力缓存；无 bundled catalog、无端点类型探测/推理探测 | gax 已覆盖"本地权威 + 可选发现 + 缓存"最小闭环；omp 的最大差距仍是内置多源合成、发现缓存 DB 与端点/能力探测广度 |
| 模型发现触发 | 启动读缓存 + 在线刷新（provider/cached TTL 2h，后台可刷新）；支持多种内置/本地/网关发现与扩展 | 启动只读缓存；`RefreshDiscovery(ctx, providerID)` 显式触发（空 providerID 刷新全部 discovery provider），设置页每 provider 有刷新按钮；15s/次请求、8MiB、64 模型探测预算 | gax 保持确定性、无隐式后台网络；omp 更自动化、覆盖面更广；gax 可在未来补后台刷新/更多 discovery 源 |
| 发现结果合并 | custom models 与 `modelOverrides` 在发现后重施；同 provider+id 替换 transport/补字段 | 显式 `models.yml` 模型优先；发现模型只补缺失 ID；探测元数据补空 `ThinkingLevels` 与发现模型 limits；显式 context/max 不被覆盖 | 合并优先级方向一致；gax 无通配 `modelOverrides`，但显式权威性更强、可预测 |
| 能力探测 | `models.db` 缓存模型元数据；未知 reasoning 时首次请求做推理/参数格式探测（30d/1d 缓存）；端点类型指纹探测 | `ProbeCapabilities` 只读 HTTP 元数据（OpenAI/Anthropic detail、Ollama `/api/show`），解析 context/max/thinking levels；不发推理请求、不消耗 token | gax 更安全、零生成成本；omp 能发现未声明 API 的行为能力，但会发探测请求，需单独批次评估 |
| 缓存格式/失效 | SQLite `models.db`（`model_cache`、`model_cache_refresh`、`model_cache_freshness`、`composed_catalog`、`thinking_capability`、`endpoint_type_detection`、`local_model_discovery_probe`）；materialization policy/静态指纹/TTL 2h | 版本 1 JSON `<models.yml>.cache.json`；provider 指纹（id/api_type/normalized endpoint/env_var/discovery）；0600 原子写；损坏缓存忽略；不写 `models.yml`；隐藏 tombstone | gax 实现简单可移植、无外部依赖；omp 缓存覆盖面与演化能力更强（SQLite、多策略、端点/思考缓存） |
| 缓存状态/TTL | 缓存 TTL/刷新/探测过期时间均持久化，`source`/`fetchedAt` 区分 bundled/models.dev/provider/cache | `DiscoveryStatus{Cached,Stale,FetchedAt,ExpiresAt}`；默认发现 TTL 24h，过期仍可用但标记 `Stale`；能力结果随缓存持久化 | gax 状态与设置页提示闭环已具备；omp 对缓存权威性与探测过期更细 |
| 发现/探测 UI | 模型 hub/provider picker、`omp models refresh`、发现/登录状态 | 设置页服务商展开操作行 `sparkles` 刷新按钮 + 发现状态行；发现模型直接进入既有模型表/默认选择/删除/连接测试；无自动刷新 | gax 把发现接入本地设置页闭环；omp 交互面更广且支持 `omp models refresh` 与多来源管理 |
| 模型身份与目标确认 | `Model` 对象携带生效参数；会话记录 provider/id；选择器/上游路由后缀；无显式用户确认 UI（依赖凭据/路由策略） | `TargetDescriptor` + `TargetID` 哈希；确认失效覆盖 endpoint/协议/凭据来源/代次；未确认零发送 | gax 的显式确认是安全优势，应保持；omp 的"选择器解析上下文感知（literal id 优先）"可借鉴到 gax 模型名解析 |
| 模型选择优先级 | CLI → scope/role → saved default → provider default → first available | `OpenOptions.Model` → Meta → Catalog 全局默认；恢复的不可用模型保留展示但请求失败并提示改选 | gax 语义更小且明确；可考虑补充"不可用默认模型告警/原因"（已有不可用提示） |
| 角色/预设 | 多角色 + 别名/逗号候选 + 预设快照 + 会话/项目存储 + 全量角色工具 | 仅全局默认与会话单模型；无角色/预设/别名 | 差异最大；gax 当前明确"不做自动模型回退/角色"，属未来批次能力 |
| 失败回退 | `retry.fallbackChains`（角色/模型/provider wildcard/前缀 wildcard），`fallbackOn`/revert/额度策略；上下文 promotion 独立 | 有限 Attempt 预算仅对**同一逻辑目标**做瞬断/限流退避与一次上下文压缩重试；不做跨目标切换 | gax 契约有意禁止自动切未授权模型；不要把 omp 回退直接引入，否则破坏确认/授权模型 |
| 启停与作用域 | `disabledProviders`（provider/discovery 均可禁，支持 path scope）优先于凭据；`enabledModels` allow-list（path scope）；`modelProviderOrder`、`cycleOrder` | 每 provider `enabled` 布尔；无模型 allow-list/路径作用域；`DefaultModel` 单值 | gax 可低成本增加 provider 级禁用与模型 allow-list（需 UI/契约），路径作用域可留待未来 |
| `models.yml` 写入 | 设置写入 global config 为主；models.yml 通常手写/模型 hub（原子写、保留多来源字段）；JSON→YAML 迁移 | 完整 CRUD API；CAS revision/指纹、ImpactToken、文件锁、原子写、损坏拒写、修订递增、发布路由 | gax 的并发/原子写/冲突语义更严密（文件后端可测试）；omp 更偏交互式配置 |
| 并发/重载 | config 主文件 watcher（保留失败层上次有效值）；模型目录后台发现/缓存刷新；不重启子代理/活动模型 | 文件锁串行化；`Reload` 全量重读解析；发现/探测/隐藏写入与目录写共享文件锁并复核 `cacheGen`；无后台 watcher；路由新请求生效、在途保留旧引用 | gax 已做到 Reload 锁外构造/指纹快路径及发现缓存冲突复核；仍无自动 watcher（当前契约靠显式 Reload/Refresh） |
| 校验错误定位 | 警告/user-facing 路径名（条目 owner/字段层级）；schema 错误集合 | `CatalogFileError{Path,Line,Column,Message}`，精确到 YAML 节点；损坏原文件绝不覆盖 | gax 定位更强；可补"错误条目列表"而非整文件失败，但这与严格模式契约冲突，需先改契约 |
| 密钥泄漏防护 | 密钥不写入 YAML 以外的公开模型/日志；命令凭据不执行于列表；脱敏兜底 | 密钥只存在 env；YAML 不含密钥值；错误/连接测试/文档禁止回显 | gax 默认面更小；未来支持字面量/命令/存储凭据时必须保持"不落盘明文 + 不日志泄漏" |
| 测试连接 | 无独立"连接测试"契约，模型列表/请求先行；有 provider usage/认证检查 | `Catalog.TestConnection` 契约：前置拦截、固定 ping、无会话历史、15s、并发槽、脱敏分类、demo attempts=0 | gax 在测试隔离与不授权方面更严格 |
| 离线/安全模式 | `models.offline` 等限制辅助服务到活动 provider（非网络防火墙）；embedded local 引擎 | `OfflineDemo` 纯内存、固定 demo/offline、拒绝磁盘/凭据/协议/模型文件/Shell；发现/探测接口返回 `ErrDiscoveryUnavailable`，不触盘不出网；发现仅读写缓存并只发元数据 GET/POST，不执行命令/不消耗 token | gax 的离线隔离与探测安全面更强；omp 本地引擎自动发现与更多端点探测不在 gax `OfflineDemo` 语义内 |
| 文档/证据 | 文档详尽、功能面大；行为测试覆盖广但外部模型需真实凭据 | 文档契约化、四态证据、doccheck 门禁；发现/探测/缓存由 `internal/catalog/discovery_test.go` 的本地 httptest 服务器覆盖，UI 由 Kite Tester 覆盖 | 分析文档可借鉴 omp 的分层说明方式，但 gax 文档契约与版本同步更严格 |

---

## 5. 对 gax 的可落地优化建议

### 5.1 已落地与可继续推进的低风险项

**已落地（本记录更新前）**：
1. **模型发现/能力探测/缓存闭环**（`a6355c9aa5`）：`ProviderSpec.Discovery` + 3 类发现源（OpenAI 兼容 / Anthropic 分页 / Ollama tags+show）、只读元数据能力探测、`<models.yml>.cache.json` 原子缓存、provider 指纹失效、发现模型隐藏 tombstone、cache/目录写并发 `cacheGen` 复核。
2. **设置页接入**（`08a234b761`）：provider 展开操作行刷新按钮、发现状态行（未刷新/缓存/过期/发现中）、按 provider 防重入与 60 秒超时；发现模型直接进入既有模型表、默认选择、删除与连接测试。
3. **安全边界**：`OfflineDemo` 拒绝发现；发现/探测不发 `Generate`、不消耗 token、不携带会话/工具/附件；错误信息只返回脱敏短句，不返回响应正文、密钥或认证头。
4. **测试证据**：`internal/catalog/discovery_test.go` 覆盖 OpenAI/Anthropic（含分页）/Ollama、探测合并、显式优先、缓存恢复/损坏/TTL、发现模型删除 tombstone、错误路径；`internal/ui` 覆盖刷新防重入、状态标签与条件渲染。

**继续可推进（仍属低风险）**：
1. **配置层语义补齐**：`thinking_levels` 元素非空/去重/合法档位校验；`default_model` 目标存在性/启用状态校验（加载时需权衡手改容错）；provider name 统一 trim 后存储。
2. **发现/探测覆盖增强**：补充更多 discovery 源（如显式 OpenAI `models` 列表变体、LiteLLM/OpenRouter 等）、OpenAI 详情端点 404 时的更多降级、模型级 baseUrl 继承等；不强求推理式能力探测。
3. **缓存演化**：为能力探测项记录独立过期/来源展示，缓存写入失败时的 UI 提示，以及可选的启动后/定时后台刷新开关（默认显式刷新，避免隐式网络）。
4. **选择器解析统一**：把 `OpenOptions.Model`/`SummaryModel` 的 `provider/model` 拆分收口到 `sdk/model` 并补齐边界测试（含 `/`、空段、首尾空白）。
5. **设置页候选联动**：把预设 `Models` 与已发现模型候选用于添加模型表单的候选下拉，同时保持自由输入；`config_hardening_test.go` 与 `discovery_test.go` 作为后续改动回归基线。

### 5.2 需要改契约或单独立项的建议（符合 omp 能力方向，但当前不做）

| 能力 | omp 做法 | gax 现状与若要继续引入需先处理 |
|---|---|---|
| 角色/模型预设/回退链 | `modelRoles` + `modelPresets` + `retry.fallbackChains` + fallbackOn/revert | gax 仍不做；与 `architecture.md` §5.3"不自动切未授权模型"冲突，且自动切目标需重做 `TargetID` 确认模型；需先登记 G 缺口与 Domain Spec |
| 字面量/命令凭据、OAuth/Keychain | `models.yml apiKey` 字面量/env/`!cmd`；`agent.db` OAuth/多账号；`AuthResolver` 多级 | gax 仅环境变量；扩展需先定义凭据引用/延迟执行/内存隔离/日志脱敏，仍不得把明文写入 `models.yml` |
| 项目级模型配置与权限分离 | `.omp/config.yml` 项目层 + path-scoped 数组 + 项目不能放宽权限 | gax 项目配置仅两键；扩大需定义"项目可路由但不可扩大授权/预算"的契约与校验 |
| 内置 catalog 合并、`modelOverrides` 通配 | bundled catalog + `modelOverrides` 精确/通配 + 尾覆盖重施 | gax 无内置 catalog/通配 overlay；后续若引入需固定"显式模型最后覆盖、发现结果可被显式覆盖"的合并顺序 |
| 后台自动发现、更多发现源、推理式探测 | 启动读缓存 + 后台刷新 + implicit local discovery + 端点类型指纹 + 未知 reasoning 的请求探测 | gax 已支持显式刷新 + 元数据探测；自动后台网络/端点指纹/实际生成探测涉及离线边界、凭据使用、隐私与成本，需单独 Domain Spec 与批次 |
| 配置 watcher/热重载 | 文件 watcher + 层失败保留旧值 + debounce | gax 以显式 `Reload`/`RefreshDiscovery` 为契约；watcher 需定义事件/线程/权限与测试稳定性 |
| 模型别名/裸 id/模糊选择 | 多级 selector、`@role`、上游路由、速度后缀 | gax 选择器仍是精确 `provider/model`；模糊匹配引入确定性与授权风险，不属于当前核心 |

### 5.3 不建议照搬的 omp 行为

- **条目级跳过非法模型**：gax 当前契约要求损坏目录整体拒绝写并显示错误页；若要改为跳过，必须同步 `architecture.md`/`go-kernel.md` 并重新定义 `LoadError`/UI 错误态与"哪些配置生效"的语义。
- **自动跨模型回退/额度轮换**：会绕过 gax 的显式目标确认与"不自动切到未授权其他模型"（§5.3）；也不符合"切换只改会话、不改全局默认"。
- **明文/命令密钥与 OAuth 多账号**：在 gax 未设计凭据库与脱敏隔离前不要引入；只做环境变量能保持最简单的泄漏面。
- **隐式后台联网与推理式能力探测**：gax 已提供显式 `RefreshDiscovery`/元数据 `ProbeCapabilities`；不应把后台自动刷新、推理调用探测或隐式端点指纹探测混入普通 `View`/`Reload`，否则破坏确定性、`OfflineDemo` 隔离与成本边界。

---

## 6. 证据附录

### 6.1 本机 omp 实测

- `omp --version` → `omp/19.9.1`
- `omp config path` → `/Users/amu/.omp/agent`
- `~/.omp/agent/models.yml` 当前 0 字节（空但存在）；`models.yml.bak.20261107135444` 存在旧自定义 provider 配置示例（含 `!jq` 形式 `apiKey` 与 `api: anthropic-messages`、`models` 内嵌字段）。
- `~/.omp/agent/config.yml` 当前仅 386 字节，包含：
  - `modelRoles`：`default: deepseek/deepseek-flash:high`、`smol: deepseek/deepseek-flash:low`、`slow: zai/glm-5.3:high`、`plan: zai/glm-5.3:high`
  - `retry.fallbackChains.default: [deepseek/deepseek-flash:high, zai/glm-5.3-flash:high]`，`retry.fallbackChains.smol: [deepseek/deepseek-flash:low]`
  - 其他 UI 字段（`symbolPreset`、`composer`、`theme`、`setupVersion`）
- `omp config list --json` 存在的模型相关设置示例：`modelRoles`、`modelPresets`、`modelPreset`、`modelRoleStorage`、`defaultThinkingLevel`、`enabledModels`、`disabledProviders`、`modelProviderOrder`、`cycleOrder`、`modelTags`、`task.agentModelOverrides`、`retry.fallbackOn`、`retry.fallbackChains`、`retry.modelFallback`、`retry.fallbackRevertPolicy`、`retry.rateLimitWalksChain`、`retry.usageAwareFallback`、`retry.maxRetries=10`、`retry.baseDelayMs=500`、`retry.maxDelayMs=300000`、`providers.*` 若干、`models.offline`、`models.noJudge`、`models.noSpotlight` 等。
- `~/.omp/agent/models.db` 表：`model_cache`、`model_cache_refresh`、`model_cache_freshness`、`composed_catalog`、`thinking_capability`、`endpoint_type_detection`、`local_model_discovery_probe`。`model_cache` 124 行 / 42 个 distinct provider id；其余四张业务表当前 0 行。
- 二进制 `strings` 可读到与上述行为一致的关键片段/错误文案，例如：
  - `Provider "${U}" is disabled. Remove "${U}" from disabledProviders to use "${f}".`
  - `Default model ${Pe} is unavailable (no credentials, or not in enabledModels)`
  - `Invalid model selector key in retry.fallbackChains: ...`
  - `retry.fallbackChains key references unknown model ...` / `... wildcard key references unknown provider ...`
  - `Model "${T}" not found. Run "omp models" to see available models.`
  - `modelOverrides`/`modelRoles`/`fallbackChains`/`apiKeyConfig` 等符号与缓存表 SQL。

### 6.2 gax 当前实现证据（模型发现/探测/缓存更新后）

- `sdk/model/catalog.go`：`ProviderSpec.Discovery`、`ModelCapabilities`、`DiscoveryStatus`、`Catalog.RefreshDiscovery` / `Catalog.ProbeCapabilities`，以及 `ErrDiscoveryUnavailable` / `ErrDiscoveryFailed`。
- `internal/catalog/cache.go`：JSON 缓存结构（`modelCache`/`providerCache`）、provider 指纹、`effectiveModels` overlay、缓存加载/清洗、发现状态、原子写。
- `internal/catalog/discovery.go`：OpenAI 兼容 / Anthropic 分页 / Ollama 发现与只读能力探测、URL 解析、认证头、响应解析、`RefreshDiscovery`/`ProbeCapabilities` 两阶段提交与错误脱敏。
- `internal/catalog/discovery_test.go`：发现/探测/缓存/删除 tombstone/配置校验测试。
- `internal/catalog/yaml.go` / `write.go`：严格 schema 的 `discovery` 字段、语义校验与写入/隐藏 tombstone 逻辑；`catalog.go`：`Reload` 与有效模型 overlay、`cacheGen` 复核、`buildBindings` 目标核对与候选释放。
- `internal/catalog/testconn.go` / `sdk/offline.go` / `sdk/catalog_offline.go`：`TestConnection`、Runtime 注入 clock/HTTP client、`OfflineDemo` 拒绝发现/探测。
- `internal/ui/catalog_settings.go` / `internal/ui/view_settings.go`：`DiscoverySig`、刷新 worker/防重入/状态标签、provider 展开刷新按钮与状态行、发现模型行；`internal/ui/catalog_settings_test.go` / `internal/ui/settings_view_test.go` 覆盖对应状态与视图。
- `internal/catalog/config_hardening_test.go`：加载语义校验、Reload 读失败/指纹快路径、锁外工厂、候选释放、外部编辑删除冲突回归。
- 已验证命令：`go test -race -count=1 ./internal/catalog ./sdk ./internal/ui`、`go test ./cmd/gax`、`CGO_ENABLED=0 go test -tags desktop ./internal/ui`、`go vet ./internal/catalog ./sdk ./internal/ui`、`go run ./scripts/doccheck`（`ok (3412 checks)`）均通过。

---

## 7. 一句话总结

omp 的模型配置是一套**"配置合成 + 多源发现/缓存 + 角色/预设/回退路由"**的大而全系统；gax 是一套**"严格本地权威目录 + 显式发现/元数据探测/缓存 + 目标确认 + 最小凭据面"**的安全内核配置。gax 现已补上模型发现、能力探测与缓存闭环，并接入设置页模型列表；仍应守住严格校验、原子写、显式确认、显式刷新和不自动切模型的边界，继续借鉴 omp 的分层配置、缓存指纹、探测与凭据状态解耦、条目级可诊断性；后续若进入后台自动发现、推理式探测、角色回退或凭据库，应作为独立批次先补契约与 G 缺口，而不是在现有 `models.yml`/`Catalog` 语义中隐式扩权。
