# 钱包和令牌结算卡住时的恢复

## 首次升级

先让所有旧版应用节点和计费工作进程停止接收新请求，等在途请求、退款与后台结算结束，正常停止旧进程，再启动新版。旧版允许先在 Redis 登记结算、稍后才进入数据库事务。新旧版本同时写账时，数据库行锁无法覆盖旧进程尚未开始的事务。回退时也要先排空写入。

保持原数据库、Redis 数据库编号和应用密钥不变。无需修改表结构、清理 Redis 或手动修改用户额度。升级前保留现有备份和异常请求日志。

## 自动恢复条件

普通结算完成后会立即释放自己的标记。若进程退出、提交回执丢失或 Redis 返回异常，钱包或令牌可能遗留 `inflight:subscription-billing|请求 ID|尝试 ID`。钱包和订阅共用这种格式。

- 余额缓存仍存在时，鉴权会短暂等候。若结算一直没有完成，等旧余额缓存自然过期后再请求。缓存有效期通常由 `SYNC_FREQUENCY` 决定，默认 60 秒。结算开始时会把即将过期的缓存延长至至少 10 秒。保护标记本身没有自动过期时间。
- 缓存已过期时，后续鉴权或普通预扣会自动尝试恢复，包含升级前遗留的标记。应用在数据库写锁下读取已提交的用户或令牌记录，用 Redis 脚本复核全部标记、缓存是否仍为空以及有无其他保护。只有检查通过才会写入新一代缓存并释放这组标记。
- 过程中不会根据日志估算费用，不会重放扣款、退款或订阅结算。原订阅回执和待对账记录保持不变。已恢复访问的历史请求仍可能需要业务对账，例如上游已返回结果而最后一笔差额从未提交。
- 数据库锁竞争超时、Redis 不可用、存在待落库余额、标记损坏或混有其他类型的未决写入时，系统保留保护。瞬时故障消除后可再发起正常请求。

## 验证

先检查应用日志中的 `recovered expired settlement cache`。其中 `target=user` 对应用户 ID，`target=token` 对应令牌记录 ID。把下列命令的 `<user_id>` 替换为实际用户 ID，在应用使用的 Redis 库中只读检查状态。

```redis
SMEMBERS task_billing:user_quota_uncertain:<user_id>
TTL user:<user_id>
TTL user_quota_uncertain:<user_id>
```

若余额缓存的 TTL 为 `-1`，说明该缓存没有过期时间。应检查 Redis 过期设置和写入错误。若同一标记持续存在，用标记中间的原始请求 ID 查询所有节点的 `direct settlement uncertain`、`subscription billing commit uncertain`、`subscription billing cache requires reconciliation` 和 `reconcile response settlement`。结合主库钱包、令牌剩余与已用额度、订阅回执和消费记录核对。不要直接删标记、重发历史扣款或按单条报错给用户补款。
