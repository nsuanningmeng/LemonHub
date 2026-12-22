# AGENTS.md — Project Conventions for LemonHub

DO NOT send optional commentary

## Overview

LemonHub is a Go-based fork of new-api. It aggregates 40+ upstream AI providers behind a unified API and adds multi-tenant reseller sites, referral commissions, support tickets, and email campaigns. The root Go module retains the `github.com/QuantumNous/new-api` import path.

## 开发与交付流程

### 日常开发

- 从用户实际使用的页面或 API 追到服务、数据库和后台任务。先确认受影响的主站与子站、角色权限、旧客户端省略字段时的行为，以及已有记录在新版中的含义。
- 按功能拆分改动，每批验证一个可观察的结果。修复缺陷时先用定向回归复现，再检查修复后的结果。涉及余额、订阅或奖励时，同时核对账本与余额在重复请求、并发和事务回滚后的值。提交结果不确定时先对账，避免重放产生第二笔入账或退款。
- 对资金、权限、迁移及跨模块改动安排独立复核，沿实际调用链检查失败路径。修复发现的问题后，重跑受影响用例。交付说明写清测试范围、跳过项及仍需验证的环境。

### 本地验证

| 改动范围 | 验证方式 |
| --- | --- |
| Go 后端 | 先运行受影响包的 `go test`。日常回归可用 `make test`，它覆盖根模块中除 `main` 外的包及独立的 `relaykit`。完整回归先在仓库根目录运行 `make build-web` 生成内嵌资源，再运行 `GOWORK=off go test ./...` 和 `GOWORK=off go vet ./...`。 |
| `relaykit/` 或其对外接口 | 在 `relaykit/` 目录分别运行 `GOWORK=off go test ./...`、`GOWORK=off go vet ./...` 和 `GOWORK=off go build ./...`。 |
| Web 前端 | 在 `web/` 按锁文件安装（`bun install --frozen-lockfile`），运行 `bun run test <测试文件>`、`bun run typecheck`，对改动文件检查 lint 和格式。只格式化涉及的文件。跨功能改动或发布前运行 `bun run test` 和 `bun run build`。组件交互和浏览器验证见 [前端规范](web/AGENTS.md)。 |

### 上游选择性同步

从最近一次同步记录取得已审查的上游 SHA，固定本次目标 SHA，逐提交对照 LemonHub 的实现。在 `docs/` 记录每项的处置及理由，包括完整或部分移植、本地已有等效实现、推迟或跳过。

按子系统移植、测试和复核，重点核对子站权限、钱包与订阅结算、已保存的定价。上游修复依赖实验性插件时，先检查能否将所需行为移植到本地原生适配器。涉及语言文件时逐键合并，保留本地译文。可参考[逐提交处置记录](docs/upstream-sync-2026-10-23.md)。

### 数据升级与发布

- 涉及启动迁移或持久化兼容性时，用含代表性旧数据的数据库验证升级和重复启动。用 MySQL 8.2 验收应用镜像升级时，在隔离环境中用原数据库镜像和卷重建容器，再将备份恢复到新卷。逐阶段比对主库及独立日志库的旧行、字段值、索引和预期 DDL，并实际使用旧凭据登录或调用 API。生产停机预算需在真实规模的克隆库上单独测量。参见 [MySQL 升级验收记录](docs/mysql82-release-v0.5.6-2026-10-24.md) 和 [生产升级手册](docs/mysql82-production-upgrade.md)。
- 执行发布任务时，从上一正式标签复核完整差异，在 `.github/release-notes/<tag>.md` 写明用户可见变化和升级影响。完整 CI 由 PR 事件或手动触发。核对通过 CI 的提交 SHA，将主分支快进到该提交，再创建并推送新的附注标签。v0.5.29 之后的版本仅发布 Docker 镜像。等待 `docker-build.yml` 完成，核对签名、镜像摘要、来源提交及 `linux/amd64`、`linux/arm64` 清单。核对 GitHub Release 的版本说明和镜像拉取命令，确认没有上传程序附件。生产部署按单独的部署任务执行。早期多平台发布流程见 [历史审查记录](docs/release-review-v0.5.6.md)。

## Tech Stack

- **Backend**: Go version pinned in `go.mod` and `relaykit/go.mod`, Gin web framework, GORM v2 ORM
- **Current frontend**: React 19, TypeScript, Rsbuild
- **Databases**: SQLite, MySQL, PostgreSQL (all three must be supported)
- **Cache**: Redis (go-redis) + in-memory cache
- **Auth**: JWT, WebAuthn/Passkeys, OAuth (GitHub, Discord, OIDC, etc.)
- **Frontend package manager**: Bun (preferred over npm/yarn/pnpm)

## Architecture

Layered architecture: Router -> Controller -> Service -> Model

```
router/        — HTTP routing (API, relay, dashboard, web)
controller/    — Request handlers
service/       — Business logic
model/         — Data models and DB access (GORM)
relay/         — AI API relay/proxy with provider adapters
  relay/channel/ — Provider-specific adapters (openai/, claude/, gemini/, aws/, etc.)
middleware/    — Auth, rate limiting, CORS, logging, distribution
setting/       — Configuration management (ratio, model, operation, system, performance)
common/        — Shared utilities (JSON, crypto, Redis, env, rate-limit, etc.)
dto/           — Data transfer objects (request/response structs)
constant/      — Constants (API types, channel types, context keys)
types/         — Type definitions (relay formats, file sources, errors)
i18n/          — Backend internationalization (go-i18n, en/zh-CN/zh-TW)
oauth/         — OAuth provider implementations
pkg/           — Internal packages (cachex, ionet)
web/           — LemonHub frontend
  src/i18n/    — Frontend internationalization (i18next, en/zh/zh-TW/fr/ru/ja/vi)
```

## Internationalization (i18n)

### Backend (`i18n/`)
- Library: `nicksnyder/go-i18n/v2`
- Languages: en, zh-CN, zh-TW

### Frontend (`web/src/i18n/`)
- Library: `i18next` + `react-i18next` + `i18next-browser-languagedetector`
- Locale files: en (fallback), zh, zh-TW, fr, ru, ja, vi
- Translation files: `web/src/i18n/locales/{lang}.json` — flat keys under `translation` use English source strings
- Usage: `useTranslation()` hook, call `t('English key')` in components
- CLI tools: `bun run i18n:sync` (from `web/`)

## Rules

### Common Code Quality

- New code should stay direct and readable. Prefer early returns, clear branches, and well-named local variables to deep nesting or layered control flow.
- Minimize nested function definitions. Use them only when required by a callback API or when keeping the closure local is clearly simpler than adding another symbol.
- Avoid adding package-level or module-level helper functions that have only one caller and do not express a stable business concept. Inline that logic at the call site instead.
- A separate function is appropriate when it represents reusable behavior, a required interface/framework callback, an exported API, a test fixture, or complex business logic that deserves direct tests.
- If a single-use helper is kept, its name must describe a durable domain concept rather than a mechanical step extracted only to shorten the caller.

### Backend Rules

**relaykit module independence:** The `relaykit/` Go module MUST remain independently buildable.

- Code under `relaykit/` MUST NOT import or depend on packages from the root `new-api` module, or rely on root-only configuration, generated files, or workspace wiring.
- Any change affecting `relaykit/` or its public APIs MUST be verified with `cd relaykit && GOWORK=off go build ./...`; a successful root-module build is not sufficient.

**JSON package:** All JSON marshal/unmarshal operations MUST use the wrapper functions in `common/json.go`:

- `common.Marshal(v any) ([]byte, error)`
- `common.Unmarshal(data []byte, v any) error`
- `common.UnmarshalJsonStr(data string, v any) error`
- `common.DecodeJson(reader io.Reader, v any) error`
- `common.GetJsonType(data json.RawMessage) string`

Do NOT directly import or call `encoding/json` in business code. `json.RawMessage`, `json.Number`, and other type definitions from `encoding/json` may still be referenced as types, but actual marshal/unmarshal calls must go through `common.*`.

**Database compatibility:** All database code MUST work with SQLite, MySQL >= 5.7.8, and PostgreSQL >= 9.6 simultaneously.

- Prefer GORM methods (`Create`, `Find`, `Where`, `Updates`, etc.) over raw SQL.
- Let GORM handle primary key generation; do not use `AUTO_INCREMENT` or `SERIAL` directly.
- Standard `SELECT ... FOR UPDATE` row locks built with GORM query methods in `model/` MUST use `lockForUpdate(tx)`. Do not use the legacy GORM v1 pattern `tx.Set("gorm:query_option", "FOR UPDATE")`, because GORM v2 silently ignores it and no lock is acquired. Do not duplicate `clause.Locking{Strength: "UPDATE"}` at call sites; the shared helper emits `FOR UPDATE` for MySQL/PostgreSQL and skips it for SQLite, where the syntax is unsupported. Dialect-specific locking with different semantics (for example, a MySQL next-key/gap lock) may use raw SQL only behind explicit database-type branches with valid fallbacks for every supported database.
- When raw SQL is unavoidable, account for dialect differences:
  - PostgreSQL uses `"column"` quoting, while MySQL/SQLite use `` `column` ``.
  - Use `commonGroupCol`, `commonKeyCol` from `model/main.go` for reserved-word columns like `group` and `key`.
  - Use `commonTrueVal`/`commonFalseVal` for boolean values.
  - Use `common.UsingMainDatabase(...)` for primary database branches and `common.UsingLogDatabase(...)` for log database branches.
- Do not use database-specific features without cross-DB fallback, including MySQL-only functions, PostgreSQL-only operators, SQLite-unsupported `ALTER COLUMN`, or database-specific JSON column types without a `TEXT` fallback.
- Migrations must work on all three databases. For SQLite, use `ALTER TABLE ... ADD COLUMN` instead of `ALTER COLUMN` (see `model/main.go` for patterns).
- Avoid GORM boolean default tags such as `gorm:"default:true"` when the default is a business rule already enforced by code. MySQL and PostgreSQL can normalize boolean defaults differently, causing GORM `AutoMigrate` to repeatedly issue `ALTER TABLE` on restart. Prefer setting these defaults in request/model normalization, hooks, constructors, or service logic; do not replace `default:true` with `default:1` unless the behavior is verified across SQLite, MySQL, and PostgreSQL.

**Relay and provider behavior:**

- When implementing a new channel, confirm whether the provider supports `StreamOptions`; if supported, add the channel to `streamSupportedChannels`.
- For request structs parsed from client JSON and re-marshaled to upstream providers, optional scalar fields MUST use pointer types with `omitempty` (for example, `*int`, `*uint`, `*float64`, `*bool`).
- Preserve explicit zero values in upstream relay request DTOs: absent client JSON fields must become `nil` and be omitted, while explicit `0`, `0.0`, or `false` values must remain non-`nil` and be sent upstream.
- Avoid non-pointer scalars with `omitempty` for optional request parameters, because zero values will be silently dropped during marshal.

**Billing expression system:** When working on tiered/dynamic billing (expression-based pricing), MUST read `pkg/billingexpr/expr.md` first. It documents the design philosophy, expression language, full architecture, token normalization rules, quota conversion, and expression versioning. All billing expression changes must follow that document.

**Billing safety invariants:** Quota/billing code MUST never produce a negative charge (a credit) from arithmetic overflow or unvalidated input. Apply defense in depth:

- Every user-controlled quantity that becomes a billing multiplier (image `n`, video `seconds`/`duration`, resolution/quality ratios, batch counts) MUST be bounded before it reaches quota calculation. Reject out-of-range values at request validation with a 400. Existing bounds: `dto.MaxImageN` for image generation count, `relaycommon.MaxTaskDurationSeconds` for task video duration, `maxTokensLimit` (`relay/helper/valid_request.go`) for `max_tokens`-family fields on every relay format (OpenAI, Claude, Gemini, Responses). Reuse these constants instead of introducing new ad hoc limits for the same concepts. When adding a new relay format or request DTO, bound its max-tokens and count fields in its validator from day one.
- Watch for validation bypass paths: passthrough fields (e.g. `Extra["parameters"]`), task `metadata` maps, and multipart form fields can carry the same quantities around the standard DTO validation. Any adaptor that reads a multiplier from such a path must enforce the same bound (or clamp) locally.
- Durations parsed from media metadata are user/upstream-controlled too: audio file headers (transcription token counting, TTS response duration) and upstream deduction numbers (e.g. Kling `FinalUnitDeduction`) can claim absurd values. Convert them with saturation before they become token counts.
- Never convert a computed quota or token count to `int` with a bare cast like `int(float64(quota) * ratio)`, `int(math.Round(...))` on unbounded input, or `int(decimal.IntPart())`. All quota rounding/conversion is centralized in `common/quota_math.go`; use those helpers: `common.QuotaFromFloat` (truncating) for float products, `common.QuotaRound` (half-away-from-zero) where rounding is intended, and `common.QuotaFromDecimal` for decimal products. `billingexpr.QuotaRound` delegates to `common.QuotaRound`. Do not reintroduce local conversion helpers or bare casts. Per-request billing and log quota values remain int32-bounded, and every clamp/NaN fallback is logged via `common.SysError` since a single request should never approach those bounds. Wallet balances, accumulated usage, and referral balances use 64-bit database storage on supported amd64/arm64 builds. Recharge credits use `common.WalletQuotaFromDecimalStrict` and `common.MaxWalletQuota` (2^53-1, exact in browser JavaScript and Redis Lua), with atomic total-balance checks; never use the per-request int32 helpers to limit a wallet recharge or total wallet balance. Token `remain_quota`/`used_quota` balances use the host `int`/database 64-bit storage domain, while each individual API billing delta remains int32-bounded. Do not use the int32 quota conversion helpers to derive or validate a token's total balance limit.
- Saturation events are also audited: each helper has a `*Checked` variant (`common.QuotaFromFloatChecked` / `QuotaRoundChecked` / `QuotaFromDecimalChecked`) that additionally returns a `*common.QuotaClamp` when clamping occurred. Billing paths that compute a charge capture that clamp onto `relayInfo.QuotaClamp` (or thread it into task settlement) and, right before writing the consume/task log, call `attachQuotaSaturation` (in `service/log_info_generate.go`) which nests the marker under the log's `other.admin_info.quota_saturation` and emits a request-correlated `logger.LogWarn`. Nesting under `admin_info` makes it admin-only for free (non-admin log views strip `admin_info`). When adding a new billing path, use the `*Checked` variant and surface the clamp the same way so the anomaly stays auditable in both the admin log UI and backend logs.
- Multiplier maps go through `types.PriceData.AddOtherRatio`, which rejects non-positive, NaN, and +Inf ratios. Do not write to `PriceData.OtherRatios` directly, and do not weaken these guards.
- Pre-consume (预扣费) and settle (结算/差额) must both be safe: a saturated oversized quota must fail pre-consume with insufficient-quota, never silently wrap. When adding a new billing path (new relay format, new task platform, new adjustment hook), trace the full chain — validation → EstimateBilling/OtherRatios → quota conversion → pre-consume → settle/refund — and confirm each step preserves these invariants.
- Fields parsed into unsigned types (`*uint`) accept huge positive JSON numbers (e.g. `18446744073686646784`, a wrapped negative); a `>= 0` check is not sufficient, an upper bound is mandatory.
- Regression tests for these invariants belong with the boundary they protect (request validators, converter helpers). See `relay/helper/openai_image_request_test.go`, `relay/common/relay_utils_test.go`, and `common/quota_math_test.go` for the expected style.

**Backend test quality:** Backend tests must protect real behavior, API contracts, billing/accounting invariants, data compatibility, or regression paths.

- Do not add tests that only improve coverage numbers, prove that code happens to run, or lock in implementation details without a user-visible or cross-module contract.
- Avoid fake fuzz/stress/smoke/performance tests built from random inputs, large loop counts, sleeps, timing comparisons, or log-only assertions.
- Avoid duplicate tests that exercise the same branch with different names but no new invariant.
- Avoid tests that force incorrect provider/protocol semantics into production code.
- Avoid tests that assert private constants, select-field lists, helper internals, or file layout when observable behavior is already covered elsewhere.
- Prefer deterministic table tests with explicit inputs and exact expected outputs.
- When tests need database, request context, user group, settings, or cache state, initialize that state explicitly inside the test fixture.
- New or substantially rewritten Go backend tests MUST use `github.com/stretchr/testify/require` for setup and fatal assertions, and `github.com/stretchr/testify/assert` for non-fatal value checks.
- Avoid hand-written assertion helpers unless they encode a reusable project-specific invariant.
- When cleaning tests, preserve meaningful regression coverage. If a deleted test covered a real contract indirectly, replace it with a smaller test that asserts that contract directly.

### Frontend Rules

- Developers and AI agents may redesign the entire LemonHub frontend and rewrite all pages and components from scratch. Choose the design language, UI libraries or custom components, information architecture, navigation, interactions, and motion freely. There is no requirement to retain existing templates, layouts, or New API's visual or interaction design.
- Preserve all features, business rules, and API compatibility. Enforce authentication, role permissions, and existing security controls. Follow [LICENSE](LICENSE) and [NOTICE](NOTICE), including the required attribution and visible upstream link.
- Use `bun` as the preferred package manager and script runner for the frontend (`web/`):
  - `bun install` for dependency installation
  - `bun run dev` for development server
  - `bun run build` for production build
  - `bun run i18n:*` for i18n tooling
- Frontend UI text must support i18n with `i18next`/`react-i18next` using the locale files and key format described above.
- In React components, use `useTranslation()` and call `t('English key')` for user-facing text.
- Follow [web/AGENTS.md](web/AGENTS.md) for frontend engineering requirements, including TypeScript, accessibility, testing, build checks, and licensing.
