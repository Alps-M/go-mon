-- 主机自监控默认关闭（用户要求：默认关闭，需要手动才能打开）：
--   agent 注册 / Web 创建 / 内置 agent 首建均不显式写 host_monitor，吃本列默认值；
--   翻转默认后新 agent 一律「主机=关闭」，由「采集 Agent → 编辑」页面开关手动启用
--   （NotifyHostConfig 即时建设备下发 ctl，agent 本地 HOST_MONITOR=1 能力开关不受影响）。
-- 仅改默认值与存量 remote agent；builtin（hub 自身）保持现状，避免升级即静默停采。
ALTER TABLE agents ALTER COLUMN host_monitor SET DEFAULT false;
UPDATE agents SET host_monitor = false WHERE kind <> 'builtin';
COMMENT ON COLUMN agents.host_monitor IS '主机自监控开关（默认 false，agent 页面“编辑”表单手动开启）';
