-- 在应用主库执行两次，间隔 60 秒，使用各自独立的查询事务。
-- 仅查询最近 10 个活动、最近 3 次发放任务及一条队头记录。分享结果前请将报错中的敏感信息打码。
-- 如果目标活动更早，请在第一条查询的 ORDER BY 前加上 WHERE c.id = 实际活动编号。
SELECT CURRENT_TIMESTAMP AS sampled_at,
       c.id AS campaign_id, c.audience, c.continuous, c.recipient_count, c.start_time, c.end_time,
       s.initialized, s.topup_done, s.topup_cursor_id, s.topup_upper_id,
       s.usage_done, s.usage_cursor_at, s.usage_cursor_id, s.backfill_end,
       s.candidate_cursor_id, s.next_candidate_check_at, s.updated_at AS state_updated_at
FROM reward_campaigns c
LEFT JOIN reward_distribution_states s ON s.campaign_id = c.id
ORDER BY c.id DESC
LIMIT 10;

SELECT CURRENT_TIMESTAMP AS sampled_at,
       t.id, t.status, t.updated_at, t.state, substr(t.error, 1, 300) AS task_error,
       l.locked_until
FROM system_tasks t
LEFT JOIN system_task_locks l ON l.type = t.type
    AND l.task_id = t.task_id AND l.locked_by = t.locked_by
WHERE t.type = 'reward_distribution'
ORDER BY t.id DESC
LIMIT 3;

-- 主库中等待首次处理的首条已确认事件。SQL 日志分库时，也可在日志库单独执行这一条。
SELECT CURRENT_TIMESTAMP AS sampled_at, id AS head_event_id, created_at, next_attempt_at
FROM reward_activity_events
WHERE confirmed = TRUE AND next_attempt_at = 0
ORDER BY id
LIMIT 1;
