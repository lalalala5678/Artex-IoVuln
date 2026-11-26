package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// =====================================================================
// 组件表
// =====================================================================
//
// components 由原 components 表改造而来：一行 = 固件里的一个软件实体。
// 复用系统既有语义字段：type 组件类型、component_name 组件名、port/open_ports
// 监听端口、technologies 相关库、task_ids 任务归属、status 复用
// pending/running/completed/ignored 四个状态词。

// ComponentKind* 是 type 列的合法取值（与 schema.sql 的 CHECK 一致）。
var ComponentKinds = []string{"web", "mqtt", "ros", "ssh", "telnet", "upnp", "onvif", "rtsp", "ftp", "other"}

// ComponentStatuses 是 status 列的合法取值：与 tasks/findings 的状态词保持一致。
var ComponentStatuses = []string{"pending", "running", "completed", "ignored"}

// Component is a row in the components table.
type Component struct {
	ID             int64    `json:"id"`
	Type           string   `json:"type"`
	CompanyID      *int64   `json:"company_id,omitempty"`
	TaskIDs        []int64  `json:"task_ids"`
	ComponentName  string   `json:"component_name"`
	Version        string   `json:"version,omitempty"`
	Vendor         string   `json:"vendor,omitempty"`
	BinaryPath     string   `json:"binary_path,omitempty"`
	ConfigPath     string   `json:"config_path,omitempty"`
	StartedBy      string   `json:"started_by,omitempty"`
	FirmwareSha256 string   `json:"firmware_sha256,omitempty"`
	Port           *int     `json:"port,omitempty"`
	Technologies   []string `json:"technologies,omitempty"`
	Status         string   `json:"status"`
	Notes          string   `json:"notes,omitempty"`
	LastSeen       string   `json:"last_seen"`

	// 任务维度来源（task_component_links），仅按任务查询时填充。
	TaskSource        string `json:"task_source,omitempty"`
	TaskSourceSummary string `json:"task_source_summary,omitempty"`
	TaskSourceNodeID  *int64 `json:"task_source_node_id,omitempty"`
}

// ComponentInput is one item accepted by insert_components.
type ComponentInput struct {
	Type           string   `json:"type"`
	Name           string   `json:"component_name"`
	Version        string   `json:"version"`
	Vendor         string   `json:"vendor"`
	BinaryPath     string   `json:"binary_path"`
	ConfigPath     string   `json:"config_path"`
	StartedBy      string   `json:"started_by"`
	FirmwareSha256 string   `json:"firmware_sha256"`
	Port           int      `json:"port"`
	Technologies   []string `json:"technologies"`
	Notes          string   `json:"notes"`
	Status         string   `json:"status"`
}

// ComponentFilter narrows ListComponents.
type ComponentFilter struct {
	Type          string // 组件类型（精确）
	NameContains  string // 组件名模糊
	Status        string // 状态（精确）
	TaskID        int64  // >0 时只看该任务
	Limit, Offset int
}

// ErrComponentInvalid 表示组件输入不合法。
var ErrComponentInvalid = errors.New("组件输入不合法")

// querier 是 *DB 与 *sql.Tx 的公共子集，便于同一份 SQL 在事务内外复用。
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
	Exec(query string, args ...any) (sql.Result, error)
}

// ComponentStore operates on the components table.
type ComponentStore struct {
	db      *DB
	company *CompanyStore
	tx      *sql.Tx
}

// Components returns the component store.
func (d *DB) Components() *ComponentStore {
	return &ComponentStore{db: d, company: d.Companies()}
}

// Companies returns the company store associated with this component store.
func (s *ComponentStore) Companies() *CompanyStore { return s.company }

// q 在执行带事务的写入时返回事务对象，否则返回库连接。
func (s *ComponentStore) q() querier {
	if s.tx != nil {
		return s.tx
	}
	return s.db
}

// visibleComponentsCTE 是「任务可见组件」的唯一口径（$1 = 任务 id）。策略每次查询实时读取，
// 改开关后立即生效：
//   - 任务开启了 share_global_components → 整个组件库；
//   - 否则 → task_ids 含本任务或其任一【直接】来源任务（task_relations，不递归）的组件，
//     以及被本任务/直接来源任务的探索图节点锚定的组件（exploration_anchors：事实、意图、
//     漏洞、流量绑定登记时写入）。锚定规则沿用 RuoJi6 的资产可见性：任务自己记录过的组件
//     必须读得到，否则用户关掉共享后，图里这些节点的主机/组件标签和意图目标会凭空消失。
//
// 来源任务只贡献自己的组件，不把自己的共享设置带给本任务；已删除的任务不参与。
// 它只管「读」：按任务归属做的写守卫（改状态、解绑、归档、删除）仍用 task_ids 成员判定。
const visibleComponentsCTE = `
context_tasks AS (
  SELECT t.id AS task_id, t.exploration_id
  FROM tasks t
  WHERE t.id=$1 AND t.deleted_at IS NULL
  UNION ALL
  SELECT source.id, source.exploration_id
  FROM task_relations relation
  JOIN tasks source ON source.id=relation.source_task_id AND source.deleted_at IS NULL
  WHERE relation.task_id=$1
),
visible_components AS (
  SELECT c.id FROM components c
  WHERE EXISTS (
    SELECT 1 FROM tasks task
    WHERE task.id=$1 AND task.deleted_at IS NULL AND task.share_global_components
  )
  OR EXISTS (SELECT 1 FROM context_tasks ctx WHERE ctx.task_id=ANY(c.task_ids))
  OR EXISTS (
    SELECT 1 FROM exploration_anchors anchor
    JOIN exploration_nodes node ON node.id=anchor.node_id
    JOIN context_tasks ctx ON ctx.exploration_id=node.exploration_id
    WHERE anchor.component_id=c.id
  )
)`

// componentScopeTargetCTE 在可见组件之上加一层 target（可见组件 id 集），给按「$1 = 任务 id、
// 其余占位符从 $2 起」组织参数的查询直接拼接。
const componentScopeTargetCTE = visibleComponentsCTE + `,
target AS (SELECT id FROM visible_components)
`

// visibleComponentScope 在 taskID>0 时返回套上任务实时可见范围的 `WITH …` 前缀和对应的过滤
// 条件，并把任务 id 放进 args 的第一位（$1），调用方的其余占位符从 $2 起、WHERE 里 AND 上
// 返回的过滤条件。taskID<=0 是组件库全局视角：两者都为空，args 不动。
func visibleComponentScope(taskID int64, args *[]any) (from, filter string) {
	if taskID <= 0 {
		return "", ""
	}
	*args = append(*args, taskID)
	return `WITH ` + componentScopeTargetCTE + ` `, "id IN (SELECT id FROM target)"
}

func componentCols() string {
	return `id, type, company_id, array_to_json(task_ids)::text,
       component_name, COALESCE(version,''), COALESCE(vendor,''),
       COALESCE(binary_path,''), COALESCE(config_path,''), COALESCE(started_by,''),
       COALESCE(firmware_sha256,''), port,
       array_to_json(technologies)::text, status, COALESCE(notes,''),
       last_seen::text`
}

// scanComponent 扫描 componentCols() 的列。
func scanComponent(sc interface{ Scan(...any) error }) (*Component, error) {
	var (
		c       Component
		taskIDs string
		techs   string
	)
	if err := sc.Scan(&c.ID, &c.Type, &c.CompanyID, &taskIDs, &c.ComponentName,
		&c.Version, &c.Vendor, &c.BinaryPath, &c.ConfigPath, &c.StartedBy,
		&c.FirmwareSha256, &c.Port, &techs, &c.Status, &c.Notes,
		&c.LastSeen); err != nil {
		return nil, err
	}
	c.TaskIDs = parseIDArray(taskIDs)
	c.Technologies = parseStringArray(techs)
	return &c, nil
}

func scanComponents(rows *sql.Rows) ([]*Component, error) {
	defer rows.Close()
	var out []*Component
	for rows.Next() {
		c, err := scanComponent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func parseIDArray(s string) []int64 {
	if s == "" || s == "null" {
		return nil
	}
	var ids []int64
	if err := json.Unmarshal([]byte(s), &ids); err != nil {
		return nil
	}
	return ids
}

func parseStringArray(s string) []string {
	if s == "" || s == "null" {
		return nil
	}
	var v []string
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil
	}
	return v
}

// marshalStringArray 把字符串切片编成 PostgreSQL 数组字面量（text[] 列用），元素加双引号并转义
// 内部的双引号和反斜杠。注意不能直接输出 JSON 数组：`["a"]` 不是合法的数组字面量，写入会报
// malformed array literal——登记组件时带上 technologies 就会整批失败。
var arrayLiteralEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

func marshalStringArray(items []string) string {
	if len(items) == 0 {
		return "{}"
	}
	escaped := make([]string, len(items))
	for i, s := range items {
		escaped[i] = `"` + arrayLiteralEscaper.Replace(s) + `"`
	}
	return "{" + strings.Join(escaped, ",") + "}"
}

// normalizeKind 校验组件类型，空值落 other。
func normalizeKind(typ string) (string, bool) {
	t := strings.ToLower(strings.TrimSpace(typ))
	if t == "" {
		return "other", true
	}
	for _, k := range ComponentKinds {
		if t == k {
			return t, true
		}
	}
	return "", false
}

// normalizeComponentStatus 校验状态词，空值落 pending。
func normalizeComponentStatus(st string) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(st))
	if v == "" {
		return "pending", true
	}
	for _, s := range ComponentStatuses {
		if v == s {
			return v, true
		}
	}
	return "", false
}

// UpsertComponents 批量登记组件。唯一键 (firmware_sha256,type,component_name,version)：
// 已存在则补齐缺失字段（版本/二进制/启动脚本），不覆盖已有值。
// 返回新增数、更新数、对应的组件 id（与 items 顺序一致）。
func (s *ComponentStore) UpsertComponents(taskIDs []int64, items []ComponentInput) (inserted, updated int, ids []int64, err error) {
	if len(items) == 0 {
		return 0, 0, nil, fmt.Errorf("%w: 至少 1 个组件", ErrComponentInvalid)
	}
	for i := range items {
		kind, ok := normalizeKind(items[i].Type)
		if !ok {
			return 0, 0, nil, fmt.Errorf("%w: 第 %d 条 type=%q 不在 %v 内",
				ErrComponentInvalid, i+1, items[i].Type, ComponentKinds)
		}
		items[i].Type = kind
		if strings.TrimSpace(items[i].Name) == "" {
			return 0, 0, nil, fmt.Errorf("%w: 第 %d 条缺 component_name", ErrComponentInvalid, i+1)
		}
		st, ok := normalizeComponentStatus(items[i].Status)
		if !ok {
			return 0, 0, nil, fmt.Errorf("%w: 第 %d 条 status=%q 不在 %v 内",
				ErrComponentInvalid, i+1, items[i].Status, ComponentStatuses)
		}
		items[i].Status = st
	}

	q := s.q()
	// nil 切片会被驱动写成 NULL，而 task_ids 要求非空数组：空时用 '{}' 字面量。
	var taskIDsArg any = "{}"
	if len(taskIDs) > 0 {
		taskIDsArg = taskIDs
	}
	for i := range items {
		it := items[i]
		var id int64
		var created bool
		row := q.QueryRow(`
INSERT INTO components
    (type, task_ids, component_name, version, vendor, binary_path, config_path,
     started_by, firmware_sha256, port, technologies, status, notes)
VALUES ($1, $2::bigint[], $3, NULLIF($4,''), NULLIF($5,''), NULLIF($6,''), NULLIF($7,''),
        NULLIF($8,''), NULLIF($9,''), NULLIF($10,0), $11::text[], $12, $13)
ON CONFLICT (COALESCE(firmware_sha256,''), type, component_name, COALESCE(version,''))
DO UPDATE SET
    version       = COALESCE(NULLIF(EXCLUDED.version,''), components.version),
    vendor        = COALESCE(NULLIF(EXCLUDED.vendor,''), components.vendor),
    binary_path   = COALESCE(NULLIF(EXCLUDED.binary_path,''), components.binary_path),
    config_path   = COALESCE(NULLIF(EXCLUDED.config_path,''), components.config_path),
    started_by    = COALESCE(NULLIF(EXCLUDED.started_by,''), components.started_by),
    port          = COALESCE(EXCLUDED.port, components.port),
    technologies  = CASE WHEN cardinality(EXCLUDED.technologies) > 0 THEN EXCLUDED.technologies ELSE components.technologies END,
    notes         = CASE WHEN EXCLUDED.notes <> '' THEN EXCLUDED.notes ELSE components.notes END,
    task_ids      = COALESCE((SELECT array_agg(DISTINCT x) FROM unnest(components.task_ids || EXCLUDED.task_ids) AS x), '{}'::bigint[]),
    last_seen     = now(),
    updated_at    = now()
RETURNING id, (xmax = 0) AS created`,
			it.Type, taskIDsArg, it.Name, it.Version, it.Vendor, it.BinaryPath, it.ConfigPath,
			it.StartedBy, it.FirmwareSha256, it.Port,
			marshalStringArray(it.Technologies),
			it.Status, it.Notes)
		if err := row.Scan(&id, &created); err != nil {
			return inserted, updated, ids, err
		}
		if created {
			inserted++
		} else {
			updated++
		}
		ids = append(ids, id)
	}
	return inserted, updated, ids, nil
}

// ListComponents returns components matching f, plus the total count for pagination.
// f.TaskID>0 时套任务的实时可见范围（visibleComponentsCTE）：本任务及直接来源任务的组件，
// 任务开启共享后是整个组件库。
func (s *ComponentStore) ListComponents(f ComponentFilter) ([]*Component, int, error) {
	where := []string{"1=1"}
	var args []any
	// $1 留给 taskID（可见范围 CTE），其余占位符从 $2 起。
	from, scope := visibleComponentScope(f.TaskID, &args)
	if scope != "" {
		where = append(where, scope)
	}
	if f.Type != "" {
		args = append(args, f.Type)
		where = append(where, fmt.Sprintf("type = $%d", len(args)))
	}
	if f.NameContains != "" {
		args = append(args, "%"+f.NameContains+"%")
		where = append(where, fmt.Sprintf("component_name ILIKE $%d", len(args)))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	clause := strings.Join(where, " AND ")

	var total int
	if err := s.q().QueryRow(from+"SELECT count(*) FROM components WHERE "+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	args = append(args, limit, offset)
	rows, err := s.q().Query(from+"SELECT "+componentCols()+" FROM components WHERE "+clause+
		fmt.Sprintf(" ORDER BY last_seen DESC, id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := scanComponents(rows)
	if err != nil {
		return nil, 0, err
	}
	// 任务视角列表同样要带来源：DSL 分支在 component_dsl.go 里回填，这里补上，
	// 否则不带 dsl/type 的默认请求（任务详情「组件」页签就是这条）拿不到 task_source*。
	if f.TaskID > 0 {
		if err := s.hydrateTaskComponentSources(f.TaskID, out); err != nil {
			return nil, 0, err
		}
	}
	return out, total, nil
}

// GetByIDs returns components by primary key.
func (s *ComponentStore) GetByIDs(ids []int64) ([]*Component, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.q().Query("SELECT "+componentCols()+" FROM components WHERE id = ANY($1::bigint[])", ids)
	if err != nil {
		return nil, err
	}
	return scanComponents(rows)
}

// DeleteByIDs removes components.
func (s *ComponentStore) DeleteByIDs(ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if err := s.purgeFindingRefs(ids); err != nil {
		return 0, err
	}
	res, err := s.q().Exec(`DELETE FROM components WHERE id = ANY($1::bigint[])`, ids)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// purgeFindingRefs 把即将删除的组件 id 从 findings.component_ids 里摘掉。
// 该列是 jsonb 数组，没有外键，不清理就会留下永久悬空 id（漏洞树会把它算成「未关联」）。
func (s *ComponentStore) purgeFindingRefs(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.q().Exec(`
UPDATE findings f
   SET component_ids = COALESCE((
        SELECT jsonb_agg(to_jsonb(v::bigint))
          FROM jsonb_array_elements_text(f.component_ids) AS t(v)
         WHERE v::bigint <> ALL($1::bigint[])), '[]'::jsonb)
 WHERE f.component_ids IS NOT NULL
   AND f.component_ids <> '[]'::jsonb
   AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(f.component_ids) AS t(v)
                WHERE v::bigint = ANY($1::bigint[]))`, ids)
	return err
}

// AttachComponentsToTask adds a task id to the given components and records provenance.
func (s *ComponentStore) AttachComponentsToTask(taskID int64, ids []int64, sourceSummary string) (int64, error) {
	if taskID <= 0 || len(ids) == 0 {
		return 0, fmt.Errorf("%w: task_id/组件 id 不能为空", ErrComponentInvalid)
	}
	q := s.q()
	res, err := q.Exec(`UPDATE components SET task_ids = (
        SELECT array_agg(DISTINCT x) FROM unnest(task_ids || $1::bigint[]) AS x
    ), updated_at = now() WHERE id = ANY($2::bigint[])`, []int64{taskID}, ids)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := q.Exec(`
INSERT INTO task_component_links(task_id, component_id, source, source_summary)
SELECT $1, unnest($2::bigint[]), 'manual', $3
ON CONFLICT (task_id, component_id) DO UPDATE SET source = 'manual', source_summary = EXCLUDED.source_summary`,
			taskID, ids, sourceSummary); err != nil {
			return n, err
		}
	}
	return n, nil
}

// DetachComponentFromTask removes one component from a task.
func (s *ComponentStore) DetachComponentFromTask(taskID, componentID int64) (bool, error) {
	q := s.q()
	res, err := q.Exec(`UPDATE components SET task_ids = array_remove(task_ids, $1), updated_at = now()
WHERE id = $2 AND $1 = ANY(task_ids)`, taskID, componentID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if _, err := q.Exec(`DELETE FROM task_component_links WHERE task_id=$1 AND component_id=$2`, taskID, componentID); err != nil {
		return true, err
	}
	return true, nil
}

// CountsByType returns component counts per type. taskID>0 时只统计该任务可见的组件
// （见 visibleComponentsCTE）。
func (s *ComponentStore) CountsByType(taskID int64) (map[string]int, error) {
	query := `SELECT type, count(*) FROM components WHERE status <> 'ignored'`
	args := []any{}
	from, scope := visibleComponentScope(taskID, &args)
	if scope != "" {
		query += ` AND ` + scope
	}
	query += ` GROUP BY type`
	rows, err := s.q().Query(from+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var t string
		var n int
		if err := rows.Scan(&t, &n); err != nil {
			return nil, err
		}
		out[t] = n
	}
	return out, rows.Err()
}

// SetTaskComponentSource records how a task↔component association was obtained.
func (s *ComponentStore) SetTaskComponentSource(taskID, componentID int64, source, summary string, nodeID *int64) error {
	return s.SetTaskComponentSources(taskID, []int64{componentID}, source, summary, nodeID)
}

// SetTaskComponentSources 批量写任务↔组件的来源行（一条 SQL，避免逐条往返）。
// 只覆盖「自动来源」：components.task_ids 的触发器会先写一行 source='system'，
// agent 登记时把它升级成 agent；而人工加入（manual）/ 组件 API（auto）等更可信的来源保持不动，
// 否则 worker 每次登记（含更新已有组件）都会把人工标注改写掉。
func (s *ComponentStore) SetTaskComponentSources(taskID int64, componentIDs []int64, source, summary string, nodeID *int64) error {
	if taskID <= 0 || len(componentIDs) == 0 {
		return nil
	}
	_, err := s.q().Exec(`
INSERT INTO task_component_links(task_id, component_id, source, source_summary, source_node_id)
SELECT $1, u.id, NULLIF($3,''), NULLIF($4,''), $5
  FROM unnest($2::bigint[]) AS u(id)
 WHERE u.id > 0
ON CONFLICT (task_id, component_id) DO UPDATE
   SET source = CASE WHEN COALESCE(task_component_links.source,'') IN ('','agent','system')
                     THEN COALESCE(EXCLUDED.source, task_component_links.source)
                     ELSE task_component_links.source END,
       source_summary = CASE WHEN COALESCE(task_component_links.source,'') IN ('','agent','system')
                     THEN COALESCE(EXCLUDED.source_summary, task_component_links.source_summary)
                     ELSE task_component_links.source_summary END,
       source_node_id = CASE WHEN COALESCE(task_component_links.source,'') IN ('','agent','system')
                     THEN COALESCE(EXCLUDED.source_node_id, task_component_links.source_node_id)
                     ELSE task_component_links.source_node_id END,
       updated_at = now()`,
		taskID, componentIDs, source, summary, nodeID)
	return err
}

// IntentComponent 是某条意图（探索节点）锚定到的组件。
// 前端用它显示「当前 worker 意图正在挖哪些组件」，所以带 intent_id 与渲染好的 label。
type IntentComponent struct {
	IntentID      int64  `json:"intent_id"`
	ComponentID   int64  `json:"component_id"`
	Type          string `json:"type"`
	ComponentName string `json:"component_name"`
	Version       string `json:"version,omitempty"`
	Status        string `json:"status"`
	Label         string `json:"label"` // 组件名 + 版本（版本为空则只有名字）
}

// IntentComponents returns the components each intent of a task is anchored to.
// 一个意图可以锚定多个组件，一个组件也可能被多条意图锚定，按 (intent, component) 去重。
func (s *ComponentStore) IntentComponents(taskID int64) ([]IntentComponent, error) {
	rows, err := s.q().Query(`
SELECT DISTINCT n.id, c.id, c.type, c.component_name, COALESCE(c.version,''), c.status
FROM exploration_anchors a
JOIN exploration_nodes n ON n.id = a.node_id
JOIN components c ON c.id = a.component_id
JOIN explorations e ON e.id = n.exploration_id
JOIN tasks t ON t.exploration_id = e.id
WHERE t.id = $1 AND n.kind = 'intent'
ORDER BY n.id, c.type, c.component_name`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IntentComponent
	for rows.Next() {
		var it IntentComponent
		if err := rows.Scan(&it.IntentID, &it.ComponentID, &it.Type, &it.ComponentName, &it.Version, &it.Status); err != nil {
			return nil, err
		}
		it.Label = it.ComponentName
		if it.Version != "" {
			it.Label = it.ComponentName + " " + it.Version
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// FirmwareCounts 按固件 sha256 汇总组件数（空 key = 未归属固件），供组件页的固件筛选。
// taskID>0 时只统计该任务可见的组件（见 visibleComponentsCTE）。
func (s *ComponentStore) FirmwareCounts(taskID int64) (map[string]int, error) {
	query := `SELECT COALESCE(firmware_sha256,''), count(*) FROM components`
	args := []any{}
	from, scope := visibleComponentScope(taskID, &args)
	if scope != "" {
		query += ` WHERE ` + scope
	}
	query += ` GROUP BY 1`
	rows, err := s.q().Query(from+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var sha string
		var n int
		if err := rows.Scan(&sha, &n); err != nil {
			return nil, err
		}
		out[sha] = n
	}
	return out, rows.Err()
}

// StatusCounts 按挖掘状态汇总组件数，供任务详情「组件」页的进度按钮使用。
// taskID>0 时只统计该任务可见的组件（见 visibleComponentsCTE）。
func (s *ComponentStore) StatusCounts(taskID int64) (map[string]int, error) {
	query := `SELECT status, count(*) FROM components`
	args := []any{}
	from, scope := visibleComponentScope(taskID, &args)
	if scope != "" {
		query += ` WHERE ` + scope
	}
	query += ` GROUP BY status`
	rows, err := s.q().Query(from+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{"pending": 0, "running": 0, "completed": 0, "ignored": 0}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// hostsForTaskDeletion 历史上返回「删除任务后不再被其他任务引用的主机」。
// 组件表没有主机维度，恒返回空。
func hostsForTaskDeletion(_ *sql.Tx, _ int64, _ int64) ([]string, error) {
	return nil, nil
}

// ErrTaskComponentInvalid 表示任务↔组件挂载参数非法（空列表、id 非正）。
var ErrTaskComponentInvalid = errors.New("invalid task component")

// ErrTaskComponentTaskNotFound / ErrTaskComponentComponentNotFound 供 server 层做 404 映射。
var (
	ErrTaskComponentTaskNotFound      = errors.New("task not found")
	ErrTaskComponentComponentNotFound = errors.New("component not found")
)

// SetTaskComponentStatus updates one component's status with a task guard:
// the component must be attached to taskID (taskID<=0 skips the guard).
func (s *ComponentStore) SetTaskComponentStatus(taskID, id int64, status string) error {
	st, ok := normalizeComponentStatus(status)
	if !ok {
		return fmt.Errorf("%w: status=%q 不在 %v 内", ErrComponentInvalid, status, ComponentStatuses)
	}
	var (
		res sql.Result
		err error
	)
	if taskID > 0 {
		res, err = s.q().Exec(`UPDATE components SET status=$2, updated_at=now()
WHERE id=$1 AND $3 = ANY(task_ids)`, id, st, taskID)
	} else {
		res, err = s.q().Exec(`UPDATE components SET status=$2, updated_at=now() WHERE id=$1`, id, st)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("组件 %d 不在本任务范围内或不存在", id)
	}
	return nil
}

// SetComponentsStatus 批量改状态，一次 UPDATE 走完。
// taskID>0 时按任务守卫（只改该任务范围内的组件），taskID<=0 是组件库全局视角。
func (s *ComponentStore) SetComponentsStatus(taskID int64, ids []int64, status string) (int64, error) {
	st, ok := normalizeComponentStatus(status)
	if !ok {
		return 0, fmt.Errorf("%w: status=%q 不在 %v 内", ErrComponentInvalid, status, ComponentStatuses)
	}
	if len(ids) == 0 {
		return 0, fmt.Errorf("%w: ids 为空", ErrComponentInvalid)
	}
	var (
		res sql.Result
		err error
	)
	if taskID > 0 {
		res, err = s.q().Exec(`UPDATE components SET status=$2, updated_at=now()
WHERE id = ANY($1::bigint[]) AND $3 = ANY(task_ids)`, ids, st, taskID)
	} else {
		res, err = s.q().Exec(`UPDATE components SET status=$2, updated_at=now()
WHERE id = ANY($1::bigint[])`, ids, st)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
