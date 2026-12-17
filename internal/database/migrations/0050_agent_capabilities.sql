-- agents.capabilities：agent 自声明的能力列表（逗号分隔，如 "upgrade"）。
-- agent hello 消息上报（整改 F-7），hub 在下发升级指令前据此前置校验：
-- 未声明 upgrade 的 agent（旧版二进制收到 upgrade_req 只会静默忽略）立即
-- 返回明确错误，而不是等待 60s 超时。
ALTER TABLE agents ADD COLUMN IF NOT EXISTS capabilities text NOT NULL DEFAULT '';
