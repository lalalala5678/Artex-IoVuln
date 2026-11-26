package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/db"
)

const (
	componentMappingAgentKey = "component_mapper"
	// componentMappingSampleLimit 快照里最多列出多少个组件；其余只计入数量，由 Agent 按需 list_components。
	componentMappingSampleLimit = 80
	// componentMappingFindingLimit 快照里每个组件最多带几条关联漏洞（新的在前），另给真实总数。
	componentMappingFindingLimit = 5
)

// taskComponentMapping starts a visible component-mapping conversation for the task.
// The component data remains sourced directly from the database and does not depend
// on this conversation. The conversation is the audit trail for the report
// (component exposure surface + startup/dependency relations). It is bound to the
// task, so on every turn its list_components / list_companies follow the task's
// sharing switch: with sharing off the report never contains another task's
// components or company scopes.
func (s *Server) taskComponentMapping(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	if s.m.pg == nil || s.chatAgentRef() == nil {
		writeErr(w, http.StatusServiceUnavailable, s.chatUnavailableReason())
		return
	}
	if agentInfo, err := s.m.pg.GetAgentByKey(componentMappingAgentKey); err != nil || agentInfo == nil || !agentInfo.Enabled {
		writeErr(w, http.StatusServiceUnavailable, "组件梳理 Agent 未启用")
		return
	}
	taskID, _ := strconv.ParseInt(t.ID, 10, 64)
	message := s.componentMappingMessage(taskID)
	title := fmt.Sprintf("组件梳理 · 任务 #%d", taskID)
	conversation, err := s.m.pg.CreateTaskConversation(componentMappingAgentKey, title, taskID, nil)
	if err != nil || conversation == nil {
		writeErr(w, http.StatusInternalServerError, "创建组件梳理会话失败")
		return
	}
	if _, err := s.m.pg.AppendConvActivity(conversation.ID, db.Activity{
		Worker: componentMappingAgentKey, Kind: "user", Summary: title, Detail: message,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "写入组件梳理会话失败")
		return
	}
	busyKey := s.convBusyKey(conversation.ID)
	s.chatMu.Lock()
	s.chatBusy[busyKey] = true
	s.chatMu.Unlock()
	s.runConversation(conversation, message, busyKey, message)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"status": "accepted", "agent_key": componentMappingAgentKey, "conversation_id": conversation.ID,
	})
}

// componentMappingMessage is the instruction sent to the agent for one task: one
// report with exactly two H2 sections (component exposure surface, startup and
// dependency relations), the rule that only real component data of the task and its
// direct source tasks may be used, the ban on probing and on modifying the component
// library, and the real component snapshot at the end.
func (s *Server) componentMappingMessage(taskID int64) string {
	message := fmt.Sprintf(`请梳理任务 #%d 的组件，并在同一次会话中输出一份报告。报告必须且只能包含下面两个二级标题（H2），可以有一两句引言和收尾，不要增加其它二级标题：

## 组件暴露面
- 哪些组件提供网络服务：逐项写明类型、端口、版本、厂商、二进制路径（binary_path）和配置文件路径（config_path）。
- 只写组件数据里有依据的内容；数据里没有的字段（端口、版本、是否真的对外可达等）一律标注“待确认”，不要臆造，也不要把「登记了端口」说成「已确认对外暴露」。

## 启动与依赖关系
- 按 started_by 整理启动链（哪个启动脚本拉起哪个组件）、每个组件来自哪个固件（firmware_sha256_prefix）、用了哪些技术（technologies），以及每个组件关联的漏洞（按快照和工具返回的真实数据；没有就写“暂无关联漏洞”）。

硬性约束：
- 只能使用当前任务及其直接关联任务的真实组件数据（下方快照，以及 list_components / list_companies 的返回）；不要把组件库里其它任务的组件当成本任务的。
- 禁止探测任何目标，禁止修改组件库，不要运行样本或读取二进制、配置文件本身。
- 没有证据的启动关系或依赖关系要标注“待确认”，不要描述成已确认的事实。`, taskID)
	if cs := s.m.Components(); cs != nil {
		if snapshot, ok := s.componentMappingSnapshot(taskID, cs); ok {
			message += "\n\n任务组件的真实快照如下；只依据快照、工具返回和任务范围整理，避免把组件库里的全局组件误当成本任务组件。未列出的组件不要逐一补写：\n" + string(snapshot)
		}
	}
	return message
}

func (s *Server) taskComponentMappingStatus(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	conversations, err := s.m.pg.ListConversations()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	title := fmt.Sprintf("组件梳理 · 任务 #%s", t.ID)
	for _, conversation := range conversations {
		if conversation.AgentKey != componentMappingAgentKey || conversation.Title != title {
			continue
		}
		busyKey := s.convBusyKey(conversation.ID)
		s.chatMu.Lock()
		running := s.chatBusy[busyKey]
		s.chatMu.Unlock()
		// A completed conversation is historical evidence, not an active run.
		// Keep looking so a newer run is not hidden by an older one, and avoid
		// making the client poll a completed conversation after page reload.
		if running {
			writeJSON(w, http.StatusOK, map[string]any{"running": true, "conversation_id": conversation.ID})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"running": false})
}

// componentMappingFinding is one finding anchored to a listed component.
type componentMappingFinding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Name     string `json:"name"`
	Status   string `json:"status"`
}

// componentMappingFindings groups the findings of one component: the true total
// plus at most componentMappingFindingLimit newest references.
type componentMappingFindings struct {
	Total    int                       `json:"total"`
	Findings []componentMappingFinding `json:"findings"`
}

// componentMappingComponent is one row of the snapshot appended to the message.
type componentMappingComponent struct {
	ID                   int64                     `json:"id"`
	Type                 string                    `json:"type"`
	Name                 string                    `json:"component_name"`
	Version              string                    `json:"version"`
	Vendor               string                    `json:"vendor"`
	BinaryPath           string                    `json:"binary_path"`
	ConfigPath           string                    `json:"config_path"`
	StartedBy            string                    `json:"started_by"`
	Port                 *int                      `json:"port,omitempty"`
	Status               string                    `json:"status"`
	FirmwareSha256Prefix string                    `json:"firmware_sha256_prefix"`
	Technologies         []string                  `json:"technologies"`
	Findings             *componentMappingFindings `json:"findings,omitempty"`
}

// componentMappingSnapshot builds the real component snapshot appended to the
// mapping message: the components visible to the task (own + direct source tasks,
// or the whole library once the user enables global sharing), at most
// componentMappingSampleLimit rows, plus counts by type (ignored excluded, the
// same figure the component page shows) and a truncated flag. Every listed row
// carries the findings anchored to it.
func (s *Server) componentMappingSnapshot(taskID int64, cs *db.ComponentStore) (json.RawMessage, bool) {
	components, total, err := cs.ListComponents(db.ComponentFilter{TaskID: taskID, Limit: componentMappingSampleLimit})
	if err != nil {
		return nil, false
	}
	counts, err := cs.CountsByType(taskID)
	if err != nil {
		return nil, false
	}
	ids := make([]int64, 0, len(components))
	for _, c := range components {
		ids = append(ids, c.ID)
	}
	findings, err := s.componentMappingFindings(taskID, ids)
	if err != nil {
		return nil, false
	}
	sample := make([]componentMappingComponent, 0, len(components))
	for _, c := range components {
		item := componentMappingComponent{
			ID: c.ID, Type: c.Type, Name: c.ComponentName, Version: c.Version, Vendor: c.Vendor,
			BinaryPath: c.BinaryPath, ConfigPath: c.ConfigPath, StartedBy: c.StartedBy, Port: c.Port,
			Status: c.Status, FirmwareSha256Prefix: c.FirmwareSha256, Technologies: c.Technologies,
			Findings: findings[c.ID],
		}
		if len(item.FirmwareSha256Prefix) > 12 {
			item.FirmwareSha256Prefix = item.FirmwareSha256Prefix[:12]
		}
		if item.Technologies == nil {
			item.Technologies = []string{}
		}
		sample = append(sample, item)
	}
	snapshot, err := json.Marshal(map[string]any{
		"components_total": total, "counts_by_type": counts,
		"component_sample": sample, "truncated": total > len(sample),
	})
	return snapshot, err == nil
}

// componentMappingFindings reads the findings of the task and its direct source
// tasks that are anchored to the given components, grouped per component. Reads
// standalone findings rows only; it never touches evidence bodies or traffic.
func (s *Server) componentMappingFindings(taskID int64, componentIDs []int64) (map[int64]*componentMappingFindings, error) {
	grouped := map[int64]*componentMappingFindings{}
	if len(componentIDs) == 0 {
		return grouped, nil
	}
	sources, err := s.m.pg.TaskSourceIDs(taskID)
	if err != nil {
		return nil, err
	}
	rows, err := s.m.pg.Query(`SELECT e.v::bigint, f.id, COALESCE(NULLIF(f.severity,''),'unassessed'), COALESCE(NULLIF(f.name,''),f.vulnclass), COALESCE(f.status,'pending')
FROM findings f
CROSS JOIN LATERAL jsonb_array_elements_text(CASE WHEN jsonb_typeof(f.component_ids)='array' THEN f.component_ids ELSE '[]'::jsonb END) e(v)
WHERE f.task_id = ANY($1::bigint[]) AND e.v ~ '^[0-9]+$' AND e.v::bigint = ANY($2::bigint[])
ORDER BY e.v::bigint, f.id DESC`, append([]int64{taskID}, sources...), componentIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var componentID, findingID int64
		var severity, name, status string
		if err := rows.Scan(&componentID, &findingID, &severity, &name, &status); err != nil {
			return nil, err
		}
		group := grouped[componentID]
		if group == nil {
			group = &componentMappingFindings{Findings: []componentMappingFinding{}}
			grouped[componentID] = group
		}
		group.Total++
		if len(group.Findings) < componentMappingFindingLimit {
			group.Findings = append(group.Findings, componentMappingFinding{ID: i64s(findingID), Severity: severity, Name: name, Status: status})
		}
	}
	return grouped, rows.Err()
}
