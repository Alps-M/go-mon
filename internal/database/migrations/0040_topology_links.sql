-- 多拓扑图（Zabbix Map / Cacti Weathermap 模式）：
--   图 topo_maps → 元素 topo_nodes（设备+固定坐标+图标）→ 连接 topo_links（可配置线上显示指标）
--   图标 topo_icons 支持导入（svg/png/jpg/webp/gif，base64 存储）。
CREATE TABLE topo_maps (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    width int NOT NULL DEFAULT 1600,
    height int NOT NULL DEFAULT 900,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- 图元素：坐标固定（查看模式静态呈现，编辑模式拖拽保存）。
-- 设备删除级联移除元素；同一设备在同图中唯一。
CREATE TABLE topo_nodes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    map_id bigint NOT NULL REFERENCES topo_maps(id) ON DELETE CASCADE,
    device_id bigint NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    x double precision NOT NULL DEFAULT 120,
    y double precision NOT NULL DEFAULT 120,
    label text NOT NULL DEFAULT '',  -- 空 = 设备名
    icon text NOT NULL DEFAULT '',   -- 前端预设图标名或 topo_icons.name，空 = 状态圆点
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (map_id, device_id)
);

-- 连接：两端为图元素；metric_a/metric_b 为线上实时显示的系列键
-- （存不带 d{device}/ 前缀的部分，如 interfaces/ifHCInOctets/7，在对应端点设备上解析实时值）。
CREATE TABLE topo_links (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    map_id bigint NOT NULL REFERENCES topo_maps(id) ON DELETE CASCADE,
    node_a bigint NOT NULL REFERENCES topo_nodes(id) ON DELETE CASCADE,
    node_b bigint NOT NULL REFERENCES topo_nodes(id) ON DELETE CASCADE,
    label text NOT NULL DEFAULT '',
    metric_a text NOT NULL DEFAULT '', -- a→b 方向线上值：a 节点设备的指标
    metric_b text NOT NULL DEFAULT '', -- b→a 方向线上值：b 节点设备的指标
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (node_a, node_b)
);

-- 导入图标：name 全局唯一（含前端预设同名的会被预设覆盖显示）。
CREATE TABLE topo_icons (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    content_type text NOT NULL, -- image/png | image/jpeg | image/webp | image/gif | image/svg+xml
    data text NOT NULL,         -- base64 正文
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (name)
);
