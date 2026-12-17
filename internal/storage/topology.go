package storage

// topology.go：多拓扑图（Zabbix Map / Cacti Weathermap 模式）持久化与图数据组装。
// 层级：topo_maps（图）→ topo_nodes（元素：设备+固定坐标+图标）→ topo_links（连线+线上指标配置）。
// 线上实时值不在本层解析：handlers 按 metric 系列键查 current_value（保持 SQL 简单、便于按图缓存）。
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TopoMap 是一张拓扑图。
type TopoMap struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	NodeCount   int64     `json:"node_count"`
	LinkCount   int64     `json:"link_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ListTopoMaps 返回全部拓扑图（含节点/连线计数）。
func (s *Store) ListTopoMaps(ctx context.Context) ([]TopoMap, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, m.name, m.description, m.width, m.height, m.created_at, m.updated_at,
		       COUNT(DISTINCT n.id), COUNT(DISTINCT l.id)
		FROM topo_maps m
		LEFT JOIN topo_nodes n ON n.map_id = m.id
		LEFT JOIN topo_links l ON l.map_id = m.id
		GROUP BY m.id ORDER BY m.id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list topo maps: %w", err)
	}
	defer rows.Close()
	var out []TopoMap
	for rows.Next() {
		var m TopoMap
		if err := rows.Scan(&m.ID, &m.Name, &m.Description, &m.Width, &m.Height,
			&m.CreatedAt, &m.UpdatedAt, &m.NodeCount, &m.LinkCount); err != nil {
			return nil, fmt.Errorf("storage: scan topo map: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetTopoMap 取单张拓扑图。
func (s *Store) GetTopoMap(ctx context.Context, id int64) (TopoMap, error) {
	var m TopoMap
	err := s.pool.QueryRow(ctx, `
		SELECT m.id, m.name, m.description, m.width, m.height, m.created_at, m.updated_at,
		       (SELECT count(*) FROM topo_nodes n WHERE n.map_id = m.id),
		       (SELECT count(*) FROM topo_links l WHERE l.map_id = m.id)
		FROM topo_maps m WHERE m.id = $1`,
		id).Scan(&m.ID, &m.Name, &m.Description, &m.Width, &m.Height, &m.CreatedAt, &m.UpdatedAt, &m.NodeCount, &m.LinkCount)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TopoMap{}, ErrNotFound
		}
		return TopoMap{}, fmt.Errorf("storage: get topo map: %w", err)
	}
	return m, nil
}

// CreateTopoMap 新建拓扑图。名称唯一（拓扑图名称唯一索引），冲突返回 ErrDuplicate。
func (s *Store) CreateTopoMap(ctx context.Context, m *TopoMap) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO topo_maps (name, description, width, height) VALUES ($1, $2, $3, $4) RETURNING id`,
		m.Name, m.Description, m.Width, m.Height).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return 0, ErrDuplicate
		}
		return 0, fmt.Errorf("storage: create topo map: %w", err)
	}
	return id, nil
}

// UpdateTopoMap 更新图基本信息。名称唯一，冲突返回 ErrDuplicate。
func (s *Store) UpdateTopoMap(ctx context.Context, id int64, name, description string, width, height int) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE topo_maps SET name=$2, description=$3, width=$4, height=$5, updated_at=now() WHERE id=$1`,
		id, name, description, width, height)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrDuplicate
		}
		return fmt.Errorf("storage: update topo map: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteTopoMap 删除拓扑图（级联删元素与连线）。
func (s *Store) DeleteTopoMap(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM topo_maps WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete topo map: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetTopoNode 取单个元素（数据面校验需要知道其设备）。
// device_id 可空（图片元素无设备），COALESCE 归一为 0 便于 int64 扫描。
func (s *Store) GetTopoNode(ctx context.Context, id int64) (TopoNode, error) {
	var n TopoNode
	err := s.pool.QueryRow(ctx, `
		SELECT id, map_id, COALESCE(device_id, 0), x, y, label, icon, sub_label, node_type, identity_key, created_at
		FROM topo_nodes WHERE id=$1`, id).
		Scan(&n.ID, &n.MapID, &n.DeviceID, &n.X, &n.Y, &n.Label, &n.Icon, &n.SubLabel, &n.NodeType, &n.IdentityKey, &n.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TopoNode{}, ErrNotFound
		}
		return TopoNode{}, fmt.Errorf("storage: get topo node: %w", err)
	}
	return n, nil
}

// ListTopoNodesByMap 返回图内全部元素。
func (s *Store) ListTopoNodesByMap(ctx context.Context, mapID int64) ([]TopoNode, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, map_id, COALESCE(device_id, 0), x, y, label, icon, sub_label, node_type, identity_key, created_at
		FROM topo_nodes WHERE map_id=$1 ORDER BY id`, mapID)
	if err != nil {
		return nil, fmt.Errorf("storage: list topo nodes: %w", err)
	}
	defer rows.Close()
	var out []TopoNode
	for rows.Next() {
		var n TopoNode
		if err := rows.Scan(&n.ID, &n.MapID, &n.DeviceID, &n.X, &n.Y, &n.Label, &n.Icon, &n.SubLabel, &n.NodeType, &n.IdentityKey, &n.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan topo node: %w", err)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ListTopoLinksByMap 返回图内全部连线。
func (s *Store) ListTopoLinksByMap(ctx context.Context, mapID int64) ([]TopoLink, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, map_id, node_a, node_b, label, metrics_a, metrics_b, bandwidth_a, bandwidth_b, style, created_at
		FROM topo_links WHERE map_id=$1 ORDER BY id`, mapID)
	if err != nil {
		return nil, fmt.Errorf("storage: list topo links: %w", err)
	}
	defer rows.Close()
	var out []TopoLink
	for rows.Next() {
		var l TopoLink
		var ma, mb []byte
		if err := rows.Scan(&l.ID, &l.MapID, &l.NodeA, &l.NodeB, &l.Label,
			&ma, &mb, &l.BandwidthA, &l.BandwidthB, &l.Style, &l.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan topo link: %w", err)
		}
		l.MetricsA, l.MetricsB = scanLinkStrings(ma), scanLinkStrings(mb)
		out = append(out, l)
	}
	return out, rows.Err()
}

// scanLinkStrings 反序列化 topo_links 的 jsonb 数组列（NULL 不会出现：列 NOT NULL DEFAULT '[]'）。
func scanLinkStrings(b []byte) []string {
	if len(b) == 0 {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal(b, &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

// TopoNode 是图上的一个元素（固定坐标 + 图标）：设备元素关联设备，图片元素仅作标注，
// external 元素是拖动过位置的未纳管邻居（identity_key 记住 LLDP 身份，邻居消失可手动删除）。
type TopoNode struct {
	ID          int64     `json:"id"`
	MapID       int64     `json:"map_id"`
	DeviceID    int64     `json:"device_id"` // 0 = 无设备（图片/external 元素）
	NodeType    string    `json:"node_type"` // device=设备元素 image=图片元素 external=未纳管邻居
	X           float64   `json:"x"`
	Y           float64   `json:"y"`
	Label       string    `json:"label"`
	Icon        string    `json:"icon"`
	SubLabel    string    `json:"sub_label"`    // 图标下方自定义文字（可含 {设备名:指标键} 宏，语法同连线标签）
	IdentityKey string    `json:"identity_key"` // external 元素身份键（host:/name:/chassis:），其余类型为空
	CreatedAt   time.Time `json:"created_at"`
}

// CreateTopoNode 在图中加入元素（node_type=image/external 时 DeviceID 传 0，落库为 NULL）。
func (s *Store) CreateTopoNode(ctx context.Context, n *TopoNode) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO topo_nodes (map_id, device_id, node_type, x, y, label, icon, sub_label, identity_key)
		VALUES ($1, NULLIF($2, 0), $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		n.MapID, n.DeviceID, n.NodeType, n.X, n.Y, n.Label, n.Icon, n.SubLabel, n.IdentityKey).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return 0, fmt.Errorf("设备已在本拓扑图中")
		}
		return 0, fmt.Errorf("storage: create topo node: %w", err)
	}
	return id, nil
}

// UpdateTopoNode 更新元素坐标/标签/图标/下方文字（拖拽保存与属性编辑共用）。
func (s *Store) UpdateTopoNode(ctx context.Context, id int64, x, y float64, label, icon, subLabel string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE topo_nodes SET x=$2, y=$3, label=$4, icon=$5, sub_label=$6 WHERE id=$1`,
		id, x, y, label, icon, subLabel)
	if err != nil {
		return fmt.Errorf("storage: update topo node: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteTopoNode 移除元素（其连线级联删除）。
func (s *Store) DeleteTopoNode(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM topo_nodes WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete topo node: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TopoLink 是图上的一条连线（线上指标按方向配置，每侧为系列键列表，顺序=槽位序）。
type TopoLink struct {
	ID         int64     `json:"id"`
	MapID      int64     `json:"map_id"`
	NodeA      int64     `json:"node_a"`
	NodeB      int64     `json:"node_b"`
	Label      string    `json:"label"`
	Style      string    `json:"style"`       // 线条样式：solid/dashed/dotted/flow/pulse，空 = 实线
	MetricsA   []string  `json:"metrics_a"`   // a→b 方向：a 节点设备的系列键列表（无 d{id}/ 前缀）
	MetricsB   []string  `json:"metrics_b"`   // b→a 方向：b 节点设备的系列键列表
	BandwidthA int64     `json:"bandwidth_a"` // a 侧带宽上限 bps（0=未配置，用于利用率着色）
	BandwidthB int64     `json:"bandwidth_b"` // b 侧带宽上限 bps
	CreatedAt  time.Time `json:"created_at"`
}

// CreateTopoLink 在图中建立连线（a/b 归一化防重复，方向语义随节点对调）。
func (s *Store) CreateTopoLink(ctx context.Context, l *TopoLink) (int64, error) {
	if l.NodeA == l.NodeB {
		return 0, fmt.Errorf("storage: topo link endpoints must differ")
	}
	a, b := l.NodeA, l.NodeB
	if a > b {
		a, b = b, a
		// 方向语义跟着节点交换：metrics/bandwidth 对调保持"各自端点"语义
		l.MetricsA, l.MetricsB = l.MetricsB, l.MetricsA
		l.BandwidthA, l.BandwidthB = l.BandwidthB, l.BandwidthA
	}
	if l.MetricsA == nil {
		l.MetricsA = []string{}
	}
	if l.MetricsB == nil {
		l.MetricsB = []string{}
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO topo_links (map_id, node_a, node_b, label, metrics_a, metrics_b, bandwidth_a, bandwidth_b, style)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (node_a, node_b) DO UPDATE SET label=EXCLUDED.label, metrics_a=EXCLUDED.metrics_a,
			metrics_b=EXCLUDED.metrics_b, bandwidth_a=EXCLUDED.bandwidth_a, bandwidth_b=EXCLUDED.bandwidth_b,
			style=EXCLUDED.style
		RETURNING id`,
		l.MapID, a, b, l.Label, l.MetricsA, l.MetricsB, l.BandwidthA, l.BandwidthB, l.Style).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create topo link: %w", err)
	}
	return id, nil
}

// UpdateTopoLink 全量更新连线标签、每侧指标列表与带宽配置。
func (s *Store) UpdateTopoLink(ctx context.Context, id int64, l *TopoLink) error {
	if l.MetricsA == nil {
		l.MetricsA = []string{}
	}
	if l.MetricsB == nil {
		l.MetricsB = []string{}
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE topo_links SET label=$2, metrics_a=$3, metrics_b=$4, bandwidth_a=$5, bandwidth_b=$6, style=$7 WHERE id=$1`,
		id, l.Label, l.MetricsA, l.MetricsB, l.BandwidthA, l.BandwidthB, l.Style)
	if err != nil {
		return fmt.Errorf("storage: update topo link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteTopoLink 删除连线。
func (s *Store) DeleteTopoLink(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM topo_links WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete topo link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- 图标库 ----

// TopoIcon 是一个导入的设备图标。
type TopoIcon struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Category    string    `json:"category"`
	ContentType string    `json:"content_type"`
	Data        string    `json:"data"` // base64
	CreatedAt   time.Time `json:"created_at"`
}

// ListTopoIcons 返回全部导入图标。
func (s *Store) ListTopoIcons(ctx context.Context) ([]TopoIcon, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, category, content_type, data, created_at FROM topo_icons ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list topo icons: %w", err)
	}
	defer rows.Close()
	var out []TopoIcon
	for rows.Next() {
		var ic TopoIcon
		if err := rows.Scan(&ic.ID, &ic.Name, &ic.Category, &ic.ContentType, &ic.Data, &ic.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan topo icon: %w", err)
		}
		out = append(out, ic)
	}
	return out, rows.Err()
}

// UpdateTopoIcon 更新图标名称与分类（单事务：改名时级联同步 topo_nodes.icon 引用）。
// 唯一约束冲突（23505）原样返回，由 handler 映射为友好提示。
func (s *Store) UpdateTopoIcon(ctx context.Context, id int64, name, category string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: update topo icon: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var oldName string
	if err := tx.QueryRow(ctx, `SELECT name FROM topo_icons WHERE id=$1`, id).Scan(&oldName); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("storage: update topo icon: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE topo_icons SET name=$2, category=$3 WHERE id=$1`, id, name, category); err != nil {
		return fmt.Errorf("storage: update topo icon: %w", err)
	}
	if oldName != name {
		if _, err := tx.Exec(ctx, `UPDATE topo_nodes SET icon=$2 WHERE icon=$1`, oldName, name); err != nil {
			return fmt.Errorf("storage: update topo icon: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: update topo icon: %w", err)
	}
	return nil
}

// CreateTopoIcon 导入图标（name 唯一）。
func (s *Store) CreateTopoIcon(ctx context.Context, name, contentType, data string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO topo_icons (name, content_type, data) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET content_type=EXCLUDED.content_type, data=EXCLUDED.data
		RETURNING id`, name, contentType, data).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create topo icon: %w", err)
	}
	return id, nil
}

// DeleteTopoIcon 删除导入图标。
func (s *Store) DeleteTopoIcon(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM topo_icons WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete topo icon: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- 图数据视图（渲染用） ----

// TopoGraphDevice 是图视图中的一个元素：元素配置 + 设备实时信息合并（图片/external 元素设备侧字段为空）。
type TopoGraphDevice struct {
	ID          int64   `json:"id"`        // topo_nodes.id（external 未持久化时为负 ID）
	DeviceID    int64   `json:"device_id"` // 0 = 图片/external 元素
	NodeType    string  `json:"node_type"` // device=设备元素 image=图片元素 external=未纳管邻居
	Name        string  `json:"name"`
	Host        string  `json:"host"`
	Status      string  `json:"status"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	Label       string  `json:"label"` // 自定义标签，空 = 设备名
	Icon        string  `json:"icon"`
	SubLabel    string  `json:"sub_label"`              // 图标下方自定义文字（可含 {设备名:指标键} 宏，实时值见图视图 node_values）
	IdentityKey string  `json:"identity_key,omitempty"` // external 元素身份键（前端拖动落库回传用，仅 external 有值）
}

// TopoLinkView 是图视图中的一条连线（含端点设备 ID 便于前端下钻）。
type TopoLinkView struct {
	ID         int64    `json:"id"`
	NodeA      int64    `json:"node_a"`
	NodeB      int64    `json:"node_b"`
	DevA       int64    `json:"dev_a"`
	DevB       int64    `json:"dev_b"`
	Label      string   `json:"label"`
	Style      string   `json:"style"`
	MetricsA   []string `json:"metrics_a"`
	MetricsB   []string `json:"metrics_b"`
	BandwidthA int64    `json:"bandwidth_a"`
	BandwidthB int64    `json:"bandwidth_b"`
}

// TopoGraphView 是一张图的完整渲染数据：静态结构 + 线上实时值。
type TopoGraphView struct {
	Map        TopoMap                           `json:"map"`
	Nodes      []TopoGraphDevice                 `json:"nodes"`
	Links      []TopoLinkView                    `json:"links"`
	Values     map[string]TopoLinkVal            `json:"values"`      // key = linkID，方向值
	NodeValues map[string]map[string]LinkSideVal `json:"node_values"` // key1 = nodeID、key2 = 设备显示名，节点下方文字宏引用指标的实时值
	Generated  time.Time                         `json:"generated"`
}

// LinkSideVal 连线单侧的实时值与展示元数据（下标与该侧已配置指标一一对应）。
type LinkSideVal struct {
	Metrics []string   `json:"metrics,omitempty"` // 该侧系列键列表（槽位序）
	Values  []*float64 `json:"values,omitempty"`  // 当前值（无数据为 nil）
	Names   []string   `json:"names,omitempty"`   // 指标名（模板 series label）
	Labels  []string   `json:"labels,omitempty"`  // 实例别名（instance_label 展开值）
	Units   []string   `json:"units,omitempty"`   // 单位（模板配置）
	Util    *float64   `json:"util,omitempty"`    // 利用率 %（首指标值 / 该侧带宽）
}

// TopoLinkVal 连线两侧的实时值与展示元数据（未配置或无数据时对应槽位为空/nil）。
type TopoLinkVal struct {
	A LinkSideVal `json:"a"` // a→b 方向
	B LinkSideVal `json:"b"` // b→a 方向
}
