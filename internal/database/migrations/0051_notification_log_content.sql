-- 0051_notification_log_content.sql：
-- 通知日志保存渲染后的发送内容（标题/正文），日志页可点开查看实际发送的消息。
ALTER TABLE notification_logs ADD COLUMN IF NOT EXISTS msg_title TEXT NOT NULL DEFAULT '';
ALTER TABLE notification_logs ADD COLUMN IF NOT EXISTS msg_body  TEXT NOT NULL DEFAULT '';
