-- 0049_session_epoch.sql：用户会话服务端撤销（整改 E-1）。
-- 会话 token 为无状态 HMAC（uid:expiry:mac），此前无法在服务端主动失效——
-- 用户被禁用/改密/删除后，已签发的 cookie 仍然有效直至自然过期。
-- 引入 per-user 递增代数 epoch：签发时纳入签名，校验时与库中当前值比对，
-- 不一致即拒绝。改密/禁用/角色变更在存储层自增 epoch，旧会话立即全部失效。
ALTER TABLE users ADD COLUMN IF NOT EXISTS session_epoch bigint NOT NULL DEFAULT 0;
