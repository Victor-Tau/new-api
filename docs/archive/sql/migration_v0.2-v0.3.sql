-- [DEPRECATED] 仅适用于文件名所示的 One API 早期版本升级，不要在当前数据库上执行。
-- 重复执行会把令牌剩余额度再次累加到用户额度；没有令牌的用户额度会变为 NULL。
UPDATE users
SET quota = quota + (
    SELECT SUM(remain_quota)
    FROM tokens
    WHERE tokens.user_id = users.id
)
