-- agent 连接来源地址（出站连接时的对端 IP，管理页展示）。
ALTER TABLE agents ADD COLUMN addr text NOT NULL DEFAULT '';
