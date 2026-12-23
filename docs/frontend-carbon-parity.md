# LemonHub Carbon 全站前端重构功能对照与进度记录

本文档以当前仓库实际代码为准，逐项记录全站前端重构前后的**用户任务、原入口与前置条件、适用角色与站点边界、用户动作与预期结果、新入口与架构位置、旧地址与参数兼容方式、验证证据与当前状态**。

> **说明**：本表仅用于防漏核对与回归验收，不对应新界面的导航层级。新界面采用 **「算力调度与账本工作台（Gateway Instrument）」** 双层顶栏 + 情境子轨 + 侧向检视面板架构，彻底脱离旧版左侧树形通用后台骨架。

---

## 一、设计方向取舍与素材许可边界

1. **三套结构方向对比（以“从异常扣费追到具体请求再回原筛选现场”为标尺）**
   - **方向 A（选定）：算力调度与账本工作台（Top Domain Ribbon + 情境子轨 + 同屏侧向分账棱镜检视器）** — 取消传统左侧树形管理菜单与千篇一律的标题+统计卡+大表模板；将全站重组为 **调度台（Pulse）**、**接入与密钥（Integrate）**、**账单与追踪（Trace & Ledger）**、**运营/代理控制面（Franchise / Control）** 四大业务域。筛选词条以可单独撤回的优先芯片呈现，点击任意异常消耗行在同屏侧向展开「配置分组优先级 vs 实际落点分组」与「输入/缓存/输出/工具分账棱镜」，关闭或按 `Esc` 即刻回到原分页与焦点。
   - **方向 B（否决）：IDE 多标签分栏工作台** — 左侧常驻对象树 + 多标签页 + 底部日志抽屉。窄屏（320px–430px）可用性差，且多标签状态与单 URL 书签可复现性冲突。
   - **方向 C（否决）：时间流/指令流工作区** — 将密钥、充值、消耗、工单混排于事件流。无法承受渠道批量运维、41 项系统设置与代理采购账本对账的全天高频密集操作。
2. **DawnUI 实测与许可边界**
   - 已核查 `csuyincs-creator/dawnui` 仓库 `LICENSE.md` 为 **PolyForm Noncommercial License 1.0.0**（非商业许可）。
   - 严格遵守商业项目合规边界：仅通过浏览器在线实测 `https://dawnuix.vercel.app/` 桌面（`1440×900`）与窄屏（`390×844`）公开演示（`#workspace`、`#analytics`、`#subscriptions`、`#finance`、`#delivery`、`agents.html#/agents`、`#thirty-three`、`#vanta` 及 `Token Search`、`Priority Toolbar`、`Tri-state Check`、`Inline Edit`、`Ghost Meter`、`Paired Ranges`、`Copy Done`、`Optimistic/Guarded Switch`、`Snap Stack`），提炼通用交互原理，**100% 独立编写 LemonHub 视觉与前端代码，零复制/移植 DawnUI 源码、CSS、SVG、插画或线上运行依赖**。
3. **AGPLv3 与 NOTICE 署名保留**
   - 显著保留 `Frontend design and development by New API contributors.` 原文与 `<https://github.com/QuantumNous/new-api>` 可见链接，保留文件版权头与 `user-agreement` / `privacy-policy` 法律链接。
4. **公开开源设计系统原版色板与弹性微交互规范**
   - **零自创配色**：全站基础与命令舱色板 100% 原样取自 **IBM Carbon Design System v11**（`@carbon/colors` 与 `@carbon/themes`，Apache-2.0，来源 `<https://www.carbondesignsystem.com/building-blocks/foundations/color/tokens>`）：
     - 浅色工作区（Carbon `Gray 10` 主题）：画布 `#f4f4f4`（`Gray 10`）、卡片/浮层 `#ffffff`（`White`）、主文字 `#161616`（`Gray 100`）、次级文字 `#525252`（`Gray 70`）、边框 `#e0e0e0`（`Gray 20`）/ `#c6c6c6`（`Gray 30`）、主交互色 `#0f62fe`（`Blue 60`）、语义状态色 `#198038`（`Green 60`）/ `#8e6a00`（`Yellow 60`）/ `#0043ce`（`Blue 70`）/ `#da1e28`（`Red 60`），卡片文字对比度均 `>= 4.99:1`。
     - 深色工作区与顶部命令舱（Carbon `Gray 100` 主题）：画布/甲板 `#161616`（`Gray 100`）、卡片/抬升层 `#262626`（`Gray 90`）、次级容器/边框 `#393939`（`Gray 80`）、主文字 `#f4f4f4`（`Gray 10`）、次级文字 `#c6c6c6`（`Gray 30`）、主交互与高对比信号色 `#78a9ff`（`Blue 40`）、语义状态色 `#42be65`（`Green 40`）/ `#f1c21b`（`Yellow 30`）/ `#fa4d56`（`Red 50`），卡片文字对比度均 `>= 6.57:1`。
   - **弹性共享布局与按压微动效**：基于 `motion/react`（`layoutId` 弹簧胶囊：`stiffness: 460, damping: 33–34`）与 CSS 弹簧缓动 `cubic-bezier(0.22, 1, 0.36, 1)`，为顶部四大业务域切换、第二层情境子轨胶囊与平滑高度折叠、首页与密钥页客户端切换胶囊及代码片段交叉滑入、日志切片归因胶囊、优先筛选芯片增删重排、原地复制态图标弹跳、全局按钮/标签页按压回弹及路由 View Transitions 提供连贯物理反馈，并严格遵循 `prefers-reduced-motion: reduce`。

---

## 二、全站能力逐项对照表

状态标记：`待重构` / `进行中` / `已实现` / `已验证` / `待环境验证`

### 2.1 公共站与身份认证

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| P-01 | 访问首页并快速理解接入方式 | `/`；读取 `/api/home_page_content` 与 `/api/status` | 访客/已登录；主站与子站（`site_id > 0` 覆盖 `system_name`、`logo`、`home_badge`、`home_title_line1/2`、`footer_html`） | 若配置外部 URL/完整 HTML/片段/Markdown 则按原沙箱与主题同步渲染；未配置时展示全新交互式「实时网关接入台（选客户端/模型 → 预览当前域名 Base URL 与配置片段）」及暂停可控的品牌展示 | `/` 全新网关门户 + 交互式接入预演台（登录后延续至接入台） | 保留 `data-home`、`resolveSystemName`、`resolveSystemLogo`、`useIframePreferences` | `已实现 / 已验证` |
| P-02 | 浏览模型广场、计算价格并查看模型详情 | `/pricing/`、`/pricing/$modelId/`；受 `HeaderNavModules.pricing`（`enabled`/`requireAuth`）控制 | 访客或登录用户（`requireAuth` 未登录时弹 5 秒倒计时登录引导或重定向 `/sign-in?redirect=...`） | 搜索、计费模式（按量/按次/分段表达式）、供应商、分组倍率、`1M`/`1K` 单位切换、**按充值汇率折算（Recharge price）**、卡片/表格视图；详情展示 24h 性能、分段/缓存动态计费拆解、自动分组链、当前域名 API 示例与客户端一键带入接入台 | `/pricing` 与 `/pricing/$modelId` 算力目录 + 模型光学规格检视抽屉/专页 | 完整保留全部 URL 查询参数（`search`,`sort`,`vendor`,`group`,`quotaType`,`endpointType`,`tag`,`tokenUnit`,`view`,`rechargePrice`） | `已实现 / 已验证` |
| P-03 | 查看模型调用排行 | `/rankings/`；受 `HeaderNavModules.rankings` 控制 | 访客或登录用户 | 切换 `today`/`week`/`month`/`year` 周期，查看榜单份额与调用趋势 | `/rankings` 模型热度观测榜 | 保留 `?period=` 查询参数与模块开关守卫 | `已实现 / 已验证` |
| P-04 | 了解推广返佣规则并测算收益 | `/affiliate/` | 访客/已登录；读取 `aff_commission_percent` 等状态 | 调节邀请人数与月均充值滑块测算收益，点击跳转注册或 `/referral` | `/affiliate` 推广合作计划页 | 保留任意路由 `?aff=` 自动捕获写入 `localStorage['aff']` | `已实现 / 已验证` |
| P-05 | 查看关于、联系、用户协议与隐私政策 | `/about/`、`/contact/`、`/user-agreement`、`/privacy-policy` | 全部访客；子站页脚与主站配置隔离 | 支持自定义 iframe/HTML/Markdown 文档或默认说明页；页脚始终显示法律链接与 New API 署名 | 公共门户文档壳层与统一合规署名栏 | 原路径完整保留 | `已实现 / 已验证` |
| P-06 | 首次部署系统初始化 | `/setup/`；未初始化时全局强制跳转，已初始化访问 `/setup` 跳回 `/` | 首次部署运维人员 | 检查数据库环境、创建初始 Root 账号、选择自用/演示/标准模式 | `/setup` 网关初始化引导台 | 保留 `beforeLoad` 初始化状态拦截 | `已实现 / 已验证` |
| P-07 | 登录、注册、找回密码、2FA 验证与 OAuth 回调 | `/sign-in`、`/sign-up`、`/register`、`/forgot-password`、`/otp`、`/reset`、`/user/reset`、`/oauth`、`/oauth/$provider` | 站点级隔离账户 `(site_id, username)`；**硬文档边界（`reloadDocument: true`）** | 密码/Passkey/GitHub/Discord/OIDC/LinuxDO/Telegram/微信扫码/自定义 OAuth 登录；Turnstile/GeeTest/腾讯验证码；TOTP 与备用码二步验证；邮箱验证码注册与白名单校验；密码重置邮件确认 | 独立安全认证舱（无第三方统计注入，与公共文档硬隔离） | 保留 `/login`→`/sign-in`、`/register`→`/sign-up`、`?redirect=` 安全校验、OAuth 绑定弹窗 `postMessage` 与 MCP 登录回跳 | `已实现 / 已验证` |
| P-08 | MCP 客户端 OAuth 授权同意 | `/mcp-consent?request=<43位token>` | 已登录用户（顶层窗口强制校验，跨登录硬刷新） | 展示客户端与回调域名、选择已有 MCP 连接或当场新建受限工具连接、处理 `409 credential_changed` 重新确认并授权/拒绝 | `/mcp-consent` 独立安全授权确认台 | 保留 43 位 token 校验、`Referrer-Policy` 隔离与 `sessionStorage['mcp_consent_login_return']` | `已实现 / 已验证` |
| P-09 | 异常状态与错误边界恢复 | `/401`、`/403`、`/404`、`/500`、`/503` 及 `/errors/$error` | 全部角色 | 明确区分未登录、无权限、未找到、服务异常与维护状态，提供返回上页或回工作台动作 | 统一诊断式错误恢复面板 | 保留 `/forbidden`→`/403` 及壳层内外全部错误路由 | `已实现 / 已验证` |

### 2.2 接入与调用

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| I-01 | 管理 API 密钥全生命周期与分组故障切换顺序 | `/keys/`（旧 `/console/token`）；受侧栏模块开关控制 | 登录用户（仅自身站点密钥） | 新建（支持 1–100 批量）、编辑、启停、删除/批量删除；额度与过期预设；单分组 vs **多分组自动故障切换链（继承全局或自定义拖拽 + 键盘上下排序 + 倍率徽章）**；模型白名单、IP 白名单、跨分组重试；**掩码展示，点击查看/复制/批量复制才按需请求 `POST /api/token/:id/key`** | **接入与密钥域（`/keys`）**：顶部集成「快速客户端接入向导」，下方为精密密钥矩阵/卡片，行内直观展示故障切换链 `#1 → #2` 与剩余额度条 | 保留 `/console/token`→`/keys`、`?page=&pageSize=&status=&filter=&token=` 全部查询参数与 `localStorage` 视图偏好 | `已实现 / 已验证` |
| I-02 | 一键生成客户端接入配置与协议唤起（Connect Hub） | `/keys` 行操作 `Connect App` / `CC Switch` / `AstrLink`，以及模型广场联动 | 登录用户；**必须基于当前受信任访问域名 `window.location.origin`（回退 `server_address`），绝不写死主站** | 选择 Claude Code、Codex CLI、Cursor、Cline/Roo、Cherry Studio、NextChat、LobeChat、Open WebUI 或 cURL/Python/TS SDK，按该密钥真实可用模型生成配置，原地反馈「已复制」或唤起 `ccswitch://` / `astrlink://` | 首页/模型详情页预选客户端与模型后可无缝带入 `/keys` 接入抽屉，也在密钥行一键直达 | 保留全部客户端模板、协议唤起安全确认与按需密钥解封 | `已实现 / 已验证` |
| I-03 | 在线调试模型与外部聊天预设 | `/playground/`（旧 `/console/playground`）、`/chat/$chatId`、`/chat2link` | 登录用户；受 `chat` 模块开关与 `status.chats` 控制 | 操练场选分组/模型、调参、流式对话、思维链折叠、单条编辑重发、按 `userId` 隔离存储与容量溢出导出保护；外部预设自动替换 `{key}`/`{address}` 内嵌或新标签打开 | 接入与密钥域子轨切换 `API 密钥` / `在线操练场` / `对话客户端` | 保留 `/console/playground`、`/console/chat/:chatId`、`/chat2link` 全部跳转行为 | `已实现 / 已验证` |

### 2.3 用量分析与日志排障

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| U-01 | 登录后首屏掌握账户健康、24h 模型明细、最近调用记录与端点状态 | `/dashboard/overview`（`/dashboard`、`/console` 默认落点） | 普通用户（引导接入/查余额与近期明细）、子站长（提醒进入代理台）、管理员（渠道/系统概览） | 查看余额/消耗/请求摘要、**近 24 小时模型用量明细表**、**最近调用记录表**、API 地址一键「点击复制」、公告栏、常见问题与 Uptime Kuma 服务健康 | **运行概览首屏（`/dashboard/overview`）**：顶部「API 地址一键点击复制 + 快捷入口」，中部「余额/24h 趋势 + 24h 模型用量表 + 最近调用记录表」，底部「端点测速 + 服务健康面板」 | 保留 `/console`→`/dashboard`→`/dashboard/overview` 与引导折叠记忆 | `已实现 / 已验证` |
| U-02 | 分析模型消耗趋势、流向分布及管理员全局统计 | `/dashboard/$section`（`models`、`flow`；`users`、`traffic` 需 `role >= 10`） | 普通用户看自身，`role >= 10` 可看全站 `users` 与 `traffic`（普通用户访问直转 `/403`） | 切换小时/天/周粒度与时间窗、导出 CSV、模型分布图与明细、Sankey 流向图（含脱敏眼睛开关）、管理员用户消耗榜与站点访问流量统计 | 调度台子轨切换 `运行概览` / `模型分析` / `流量流向` / `用户排行(管)` / `访问统计(管)` | 保留图表偏好 `localStorage` 与权限路由守卫 | `已实现 / 已验证` |
| U-03 | 追查单笔消耗、核对分段计费与重试链路（普通/绘图/任务日志） | `/usage-logs/$section`（`common`、`drawing`、`task`；旧 `/console/log`、`/console/midjourney`、`/console/task`） | 普通用户仅见用户字段；`role >= 10` 可切 `全部 / 仅自己`，可见渠道、重试链、亲和性缓存、`quota_saturation` 饱和告警及 `View Request Body` | 按类型/模型/密钥/分组/请求 ID/时间段（管理员含用户/渠道）筛选；可单独移除激活筛选芯片；点击行在同屏侧向/抽屉打开**「计费棱镜与路由追踪单」**（明确区分密钥配置的故障切换链与本次实际落点分组、套餐 vs 钱包扣费来源、输入/缓存/输出/工具分项、绘图与任务媒体预览） | **账单与追踪域（`/usage-logs/$section`）**：顶部实时区间汇总条 + 优先筛选芯片轨 + 密集表格/移动卡片 + 侧向计费追踪面板 | 完整保留分享链接中的所有查询参数、分页、眼睛脱敏开关及返回原位置焦点 | `已实现 / 已验证` |

### 2.4 资金、套餐订阅与奖励

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| F-01 | 在线充值、兑换码充值与查看充值订单状态 | `/wallet/`（旧 `/console/topup`）；支持 `?show_history=true` 与 `?pay=fail\|pending\|success` 返回提示 | 登录用户；**子站采购钱包耗尽或未配易支付时 `enable_online_topup=false` 自动降级隐藏在线支付，保留兑换码**；管理员在订单历史可查看全站订单并手动补单 `Complete Order` | 预设档位与折扣徽章、自定义金额实时询价（竞态保护）、EasyPay/Stripe/Waffo/Waffo Pancake/Creem 支付确认（禁止重复提交）、32 位兑换码粘贴提取充值、订单流水搜索与状态区分（待确认/失败/已到账） | **账单与追踪域 → 资金与订阅（`/wallet`）**：顶部「余额与扣费优先级回路（套餐余量 vs 钱包余额 + 历史消耗）」，左右分区「资金注入（在线/兑换码）」与「套餐订阅」，以及「支付返回状态横幅」 | 保留 `/console/topup`→`/wallet`、`?show_history=true` 自动开单据弹窗、`?pay=` 状态提示 | `已实现 / 已验证` |
| F-02 | 购买/续订套餐并调整扣费先后顺序 | `/wallet/` 内 `SubscriptionPlansCard` | 登录用户 | 查看生效中/已过期套餐剩余额度、下次重置时间与到期时间；切换扣费策略（优先套餐/优先钱包/仅套餐/仅钱包）；通过余额或外部网关购买/叠加续订 | `/wallet` 内置「套餐余量仪表与扣费顺序选择器」 | 保留全部网关跳转方式（Safari 同页 POST 兼容等） | `已实现 / 已验证` |
| F-03 | 领取平台奖励与手气红包 | `/rewards/` 及全局自动弹窗 `RewardsNotification` | 登录用户 | 顶部导航待领角标提醒、区分固定额度奖励与随机红包、领取入账与历史记录 | 账单与追踪域子轨 `奖励中心（/rewards）` + 全局会话级提示 | 保留 `sessionStorage['rewards:dismissed:<userId>']` 防打扰机制 | `已实现 / 已验证` |

### 2.5 多租户子站与代理后台

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| S-01 | 子站代理商运营自己的站点、收款与采购钱包 | `/site-admin/`；**严格仅限 `role === ROLE.SITE_ADMIN (5)`**（普通用户、主站管理员、Root 访问均回 `/403`） | 子站站长（`SITE_ADMIN`） | 查看**分账结算回路**（采购钱包余额 `厘/¥`、进货折扣率、在线充值健康状态、低额预警阈值修改、采购流水筛选）；生成/作废本子站兑换码并导出 CSV；配置子站品牌/Logo/公告/页脚/首页文案；配置本子站易支付商户；设置零售模型加价倍率（受平台上限约束） | **代理经营台（`/site-admin`）**：顶部常驻「零售收款 → 批发扣款 → 利润空间与在线充值可用性诊断条」，下方五大经营工作面 | 保留 `role === 5` 严格隔离与全部 `site-admin` 接口契约 | `已实现 / 已验证` |
| S-02 | 主站管理员管理全部子站、充值调账与对账 | `/sub-site-management/`；`role >= 10` | 主站管理员 / Root | 搜索/筛选子站、新建/编辑子站（域名列表、绑定站长、进货折扣率、零售加价及上限、白标配置）；打开子站采购钱包充值、正负手工调账（必填备注）与流水；**一键全站采购账本对账（`Reconcile` 标红不一致站点）** | **平台控制面 → 租户与子站管理（`/sub-site-management`）** | 保留 `?page=&pageSize=&filter=&status=` 与对账弹窗契约 | `已实现 / 已验证` |

### 2.6 推广返佣、工单支持与邮件活动

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| G-01 | 查看邀请返佣、划转余额、全站排行及现金推广员结算 | `/referral/`（及 `/wallet` 返佣卡） | 普通用户（划转至余额）；**现金结算推广员 `is_cash_settled`（隐藏划转余额，显示待结现金/已结现金）**；`role >= 10` 见全站返佣榜；**`role === 100` Root 专属录入线下现金结算单** | 复制当前域名邀请链接、查看激活人数与贡献榜、划转返佣额度；管理员搜索排序全站返佣榜；Root 为现金推广员执行防超付线下结算并查历史 | `/referral` 推广与返佣账本（角色自适应展示个人返佣 / 现金结算账单 / 全站运营排行） | 保留 `is_cash_settled` 与 Root 专属资金权限边界 | `已实现 / 已验证` |
| G-02 | 用户提交与跟进支持工单 | `/console/tickets` | 登录用户（本站点工单隔离） | 按状态筛选、按后台配置工单类型自动填充模板、上传最多 N 张图片附件、Markdown 编辑预览、详情 10 秒轮询对话、回复与结单 | 支持工单台（`/console/tickets`，采用左列表/右会话或弹窗响应式检视） | **严格保留 `/console/tickets` 真实路由（不被 `legacy-route.ts` 重定向）** | `已实现 / 已验证` |
| G-03 | 管理员处理工单与清理附件 | `/console/tickets-admin`；`role >= 10` | 主站管理员 / Root | 多维筛选（状态/类型/优先级/用户 ID/关键词）、就地改状态与优先级、带图回复、按小时/天数清理孤儿附件或已关闭工单 | 运营工单调度台（`/console/tickets-admin`） | **严格保留 `/console/tickets-admin` 真实路由与窄屏清理弹窗可滚动到底部契约** | `已实现 / 已验证` |

### 2.7 平台高密度运营与系统设置

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| O-01 | 管理上游渠道、优先级拖拽、标签聚合、多密钥与工具兼容性 | `/channels/`（旧 `/console/channel`）与 `/channels/tool-compatibility` | `role >= 10`，细粒度遵循 `channel` 权限（`read`/`operate`/`write`/`sensitive_write`/`secret_view`） | 表格/卡片视图、紧凑模式、优先级层拖拽排序、标签聚合模式、批量启停/改标签/绑风控/删除；全量测速/更余额/查上游更新/修复一致性；单渠道测试、余额、拉取模型、Ollama 管理、多密钥管理、Codex 用量重置、2FA 验证查看密钥；四分区渠道抽屉与工具调用兼容探测台 | **平台控制面 → 渠道供给矩阵（`/channels` & `/channels/tool-compatibility`）** | 保留全部 `localStorage` 列宽/列显隐/标签模式记忆与权限置灰/隐藏边界 | `已实现 / 已验证` |
| O-02 | 管理模型元数据、供应商、预填组、广场排序与算力部署 | `/models/$section`（`metadata`、`deployments`；旧 `/console/models`、`/console/deployment`） | `role >= 10`（广场排序为 Root 专属） | 搜索/供应商/状态/同步源筛选、批量删除、缺失模型检测一键补齐、上游元数据同步冲突解决、供应商增删改查、预填组管理、广场排序；io.net GPU 部署集群创建/日志/续期/删除 | **平台控制面 → 模型目录与部署（`/models/$section`）** | 保留窄屏（320px）超长无空格供应商名称不溢出契约 | `已实现 / 已验证` |
| O-03 | 管理平台用户、配额调账、绑定解绑、订阅授予与细粒度权限 | `/users/`（旧 `/console/user`） | `role >= 10`（提升管理员、管理员权限矩阵、返佣比例覆盖与现金推广员标记仅 Root 可改） | 搜索与角色/状态/分组筛选、行内配额原子加减/覆盖、启停/升降级/删除、批量操作、查看并解绑邮箱/OAuth、管理用户订阅、重置 Passkey/2FA、开启请求体录制诊断 | **平台控制面 → 用户与权限账本（`/users`）** | 保留 Root 账号保护与细粒度 `authz` 目录联动 | `已实现 / 已验证` |
| O-04 | 审查内容风控事件、证据链与发布策略版本 | `/content-risk/` | `canViewContentRisk(user)`（`SITE_ADMIN` 仅本子站只读记录；`ADMIN`/`SUPER_ADMIN` 按 `content_risk` 权限细分） | 查看概览与 Omni 审核用量、审查记录与原始/脱敏证据、执行备注/误报/确认违规/封禁/解封（禁止自审）、处理上游通知、按站点草稿/预览/发布/回滚 9 大风控策略分区、清理缓存与证据 | **风险与合规审计台（`/content-risk`）** | 保留子站长与主站管理员的严格数据与动作边界 | `已实现 / 已验证` |
| O-05 | 管理平台兑换码、奖励活动与订阅方案 | `/redemption-codes/`、`/reward-campaigns/`、`/subscriptions/` | `role >= 10`（订阅受支付合规确认门控） | 批量生成 1–100 兑换码并复制/清理失效码；创建固定/随机奖励活动（预览人数、幂等请求 ID 重试保护）；创建/编辑订阅套餐（含余额支付、周期重置、Waffo Pancake 一键建品、全员配额重置） | **平台控制面 → 商业与激励组（`/redemption-codes`、`/reward-campaigns`、`/subscriptions`）** | 保留 `/console/redemption`、`/console/subscription` 跳转与幂等防重 | `已实现 / 已验证` |
| O-06 | 查看运行时系统诊断与管理 7 大组 41 项系统设置 | `/system-info/` 与 `/system-settings/<group>/$section`（旧 `/console/setting?tab=...`） | **严格仅限 `role === ROLE.SUPER_ADMIN (100)`** | 查看 Go 内存/协程/磁盘/缓存指标；管理 `site`(4)、`auth`(5)、`billing`(6，含**未设价模型提醒**、**分段计费表达式可视化编辑器**、**上游价格同步**、**分组原子改名**、**支付合规短语门控**)、`models`(7，含**渠道亲和性缓存清理**)、`security`(4)、`content`(7)、`operations`(11，含**批量营销邮件发送与状态轮询**、**退订抑制列表**、**异步日志清理进度条**)；**未保存离开拦截（`FormNavigationGuard`）** | **核心引擎设置中心（`/system-settings`）**：不再把整站主导航替换掉，而是保留顶部全局域导航，在工作区内采用「左侧即时可搜索的 7 域 41 节索引面板 + 右侧高密度配置画布」 | 完整保留全部 41 个子路径及 `/console/setting?tab=*` 映射、`monitoring`→`routing-reliability` 兼容 | `已实现 / 已验证` |

### 2.8 跨页面全局能力

| 编号 | 用户任务 | 原入口与前置条件 | 角色与站点边界 | 用户动作与预期结果 | 新入口与交互设计 | 兼容方式 | 验证证据与状态 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| X-01 | 个人资料、账号绑定、安全凭据、签到与个性化侧栏 | `/profile/`（旧 `/console/personal`） | 登录用户（MCP 连接按 `can_manage_mcp_credentials` 门控） | 改昵称、绑定邮箱/微信/Telegram/GitHub/Discord/OIDC/LinuxDO/自定义 OAuth、通知渠道（邮件/Webhook/Bark/Gotify）与**接受未设价模型/记录 IP/营销邮件开关**、活跃热力图、每日签到日历、修改密码（会话轮转）、系统访问令牌、Passkey、2FA、活跃设备会话吊销、个人导航模块显隐 | **账户与安全中心（`/profile`）** | 保留 `/console/personal`→`/profile` 与全部弹窗流程 | `已实现 / 已验证` |
| X-02 | 主题明暗、10 套色板、衬线/无衬线字体、圆角、字号密度、版心宽度、RTL、多语言与跨标签会话同步 | 全局 `ConfigDrawer`、`LanguageSwitcher`、`CommandMenu (⌘K)`、`NotificationPopover`、`AnnouncementBanner`、`AuthStore` | 全站共享偏好 | 切换明暗/跟随系统、10 套预设色板、Sans/Serif（Lora）、圆角 `0`–`xl`、密度 `sm`–`xl`、全宽/居中版心、LTR/RTL、7 种语言（`en`/`zh`/`zh-TW`/`fr`/`ru`/`ja`/`vi`）；跨标签页登录/登出即时隔离缓存与状态；窄屏与短屏（`<=30rem`）无横向溢出且操作可达 | 顶部全局仪器栏集成 `⌘K 指令面板`、`公告与时间线抽屉`、`语言切换`、`外观实验室（ConfigDrawer）` | **100% 保留既有 `localStorage` 键名（`newapi:theme:v1:*`、`i18nextLng` 等）与 `body[data-theme-*]` 属性契约** | `已实现 / 已验证` |

---

## 三、验证证据与状态分级汇总

| 验证维度 | 执行命令 / 范围 | 结果 | 状态分级 |
| --- | --- | --- | --- |
| TypeScript 全量类型检查 | `cd web && bun run typecheck`（`bun check -b`，1,615 文件 / 2 个 TS 项目） | `0 errors` | `已实现 / 已验证` |
| Oxlint 静态检查 | `cd web && bun run lint`（1,571 文件，186 条规则） | `0 warnings, 0 errors` | `已实现 / 已验证` |
| AGPLv3 版权头与主题编译校验 | `cd web && bun run copyright:check && bun run theme:check` | `1,627 文件通过，2 套主题产物一致` | `已实现 / 已验证` |
| 7 语种国际化同步 | `cd web && bun run i18n:sync`（`en`/`zh`/`zh-TW`/`fr`/`ja`/`ru`/`vi` 全量脚本写入 122 项新增键） | `en` / `zh` `missingCount: 0`，`extrasCount: 0` | `已实现 / 已验证` |
| Vitest 单元与行为回归测试 | `layout`（9 文件 49 用例）、`dashboard`（17 文件 95 用例）、`keys`（17 文件 88 用例，含新增 `client-integration-workbench.test.tsx`）、`usage-logs`（22 文件 152 用例）、`wallet/site-admin/sub-site/referral/rewards/tickets/profile`（30 文件 196 用例，含新增 `payment-return-banner.test.tsx`）、`home/auth/pricing/channels/system-settings`（82 文件 660 用例，含新增 `engine-matrix-search.test.tsx`） | 合计 **177 个受影响核心测试文件 / 1,240 项用例全部通过** | `已实现 / 已验证` |
| Playwright 真浏览器视觉与移动端 E2E | `cd web && CI=1 CHROMIUM_PATH=/usr/bin/google-chrome bun run test:appearance`（覆盖 `appearance.spec.ts`、`mcp-consent.spec.ts`、`mobile-dialog.spec.ts`、`mobile-layout.spec.ts`：10 套色板、明暗对比度 >= 4.5、Serif 字体级联、`320×568`/`390×664`/`844×390`/`1024×768`/`1920×1080` 居中版心、窄屏无横向溢出、MCP OAuth 硬文档回跳） | **34 / 34 全部通过** | `已实现 / 已验证` |
| Rsbuild 生产构建与 Go 内嵌服务启动 | `cd web && bun run build` + `GOWORK=off go vet . && GOWORK=off go build` + 隔离 SQLite 实例 `GET /api/status` 与 `GET /` 内嵌静态资源核验 | 构建成功，`/api/status` 与内嵌前端脚本正常响应 | `已实现 / 已验证` |
| 桌面（`1440×900`）与窄屏（`390×844`）运行期实拍对比 | 基线 14 张 vs 重构后 20 张（覆盖公共门户、认证舱、调度概览、密钥接入工作台、通用日志、侧向计费棱镜抽屉、钱包与订阅、子站代理结算回路、渠道供给矩阵、系统引擎矩阵） | 全部实拍核验无截断、无重叠、灰度剪影与内部版式独立 | `已实现 / 已验证` |
| 受阻项 | 无 | 无受阻功能 | `无受阻` |
| 待生产/真实外部环境验证项 | 真实外部支付网关（Stripe / EasyPay / Waffo / Creem）异步 Webhook 到账回调、真实第三方 OAuth / Passkey 硬件认证器回调、真实多域名子站反向代理 Host 头分流、Uptime Kuma 外部监控源嵌入 | 前端协议与路由参数契约均已通过自动化用例与模拟接口验证；外部第三方联调需在配置真实密钥的预发/生产环境核验 | `待环境验证` |
