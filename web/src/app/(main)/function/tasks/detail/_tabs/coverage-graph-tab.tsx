"use client";
import * as React from "react";

import Link from "next/link";

import type { Graph as G6Graph } from "@antv/g6";
import {
  AppWindow,
  Boxes,
  Building2,
  ChevronDown,
  ChevronUp,
  Globe,
  Link2,
  ListTree,
  Loader2,
  type LucideIcon,
  Package,
  Radio,
  RefreshCw,
  RotateCcw,
  Server,
  Terminal,
  Waypoints,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { translateFixedUIText } from "@/i18n/fixed-ui-text";
import { type UITranslate, useUITranslation } from "@/i18n/use-ui-translation";
import { api } from "@/lib/api";
import type { CoverageComponentRef, CoverageComponentRefs, CoverageGraphEdge, CoverageGraphNode } from "@/lib/types";
import { cn, withFrom } from "@/lib/utils";

// 每个父节点下、同一类型的子节点默认展示的数量；超出折叠，"展示更多"每次再拉这么多。
const FOLD_LIMIT = 12;
const FOLD_STEP = 12;

// kind 是组件类型名（web/mqtt/...）或叶子 "component"。
type Kind = string;

type KindMeta = { label: string; icon: LucideIcon; iconBg: string; hex: string; size: number };

// 文案目前是中文字面量：metaOf 统一经 translateFixedUIText 走 ui，目录里补上同名条目后不改这里就能翻译。
const LEAF_META: KindMeta = { label: "组件", icon: Package, iconBg: "bg-emerald-600", hex: "#059669", size: 26 };

// 分组节点按组件类型着色，跟组件库页的类型语义一致。
const TYPE_META: Record<string, KindMeta> = {
  web: { label: "Web 服务", icon: Globe, iconBg: "bg-sky-600", hex: "#0284c7", size: 40 },
  mqtt: { label: "MQTT", icon: Waypoints, iconBg: "bg-violet-600", hex: "#7c3aed", size: 40 },
  ros: { label: "ROS", icon: Boxes, iconBg: "bg-indigo-600", hex: "#4f46e5", size: 40 },
  ssh: { label: "SSH", icon: Terminal, iconBg: "bg-teal-600", hex: "#0d9488", size: 40 },
  telnet: { label: "Telnet", icon: Terminal, iconBg: "bg-lime-600", hex: "#65a30d", size: 40 },
  upnp: { label: "UPnP", icon: Radio, iconBg: "bg-cyan-600", hex: "#0891b2", size: 40 },
  onvif: { label: "ONVIF", icon: AppWindow, iconBg: "bg-fuchsia-600", hex: "#c026d3", size: 40 },
  rtsp: { label: "RTSP", icon: Link2, iconBg: "bg-rose-600", hex: "#e11d48", size: 40 },
  ftp: { label: "FTP", icon: Server, iconBg: "bg-amber-600", hex: "#d97706", size: 40 },
  other: { label: "其它", icon: Building2, iconBg: "bg-slate-600", hex: "#475569", size: 40 },
};

// metaOf 保证任何 kind 都有兜底，不再出现 undefined.label 的崩溃。
function metaOf(kind: string, ui: UITranslate): KindMeta {
  const meta =
    kind === "component"
      ? LEAF_META
      : (TYPE_META[kind] ?? { label: kind, icon: Boxes, iconBg: "bg-slate-500", hex: "#64748b", size: 36 });
  return { ...meta, label: translateFixedUIText(meta.label, ui) };
}

// G6 节点图标用平台一致的 lucide 图标：把 lucide 的 SVG 路径（v1.22）渲染成白色描边的
// data URI，作为节点 iconSrc（白色在实色/灰色底上都清晰）。手写内嵌，避免 react-dom/server
// 在 React19/Next 客户端打包的问题。
function svgUri(inner: string, filled = false): string {
  const attrs = filled
    ? 'fill="#fff" stroke="none"'
    : 'fill="none" stroke="#fff" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"';
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" ${attrs}>${inner}</svg>`;
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

const TYPE_ICON_SVG = svgUri(
  '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>',
);
const LEAF_ICON_SVG = svgUri(
  '<path d="M16 16h6"/><path d="M19 13v6"/><path d="M21 10V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l2-1.14"/>',
);
const KIND_ICON = (kind: string) => (kind === "component" ? LEAF_ICON_SVG : TYPE_ICON_SVG);

const FOLD_ICON = svgUri(
  '<circle cx="5" cy="12" r="1.6"/><circle cx="12" cy="12" r="1.6"/><circle cx="19" cy="12" r="1.6"/>',
  true,
);

// ---------------------------------------------------------------------------
// Folding: full graph → currently-visible node/edge set (自顶向下级联折叠)。
// ---------------------------------------------------------------------------
type FoldNode = {
  fold: true;
  key: string;
  groupId: string;
  parentKey: string;
  kind: Kind;
  hidden: CoverageGraphNode[];
};
type AssetRenderNode = { fold: false; key: string; kind: Kind; node: CoverageGraphNode };
type RenderNode = AssetRenderNode | FoldNode;

function sortChildren(a: CoverageGraphNode, b: CoverageGraphNode): number {
  if (a.tested !== b.tested) return a.tested ? -1 : 1;
  return (a.label || "").localeCompare(b.label || "");
}

function computeVisible(
  nodes: CoverageGraphNode[],
  edges: CoverageGraphEdge[],
  expanded: Map<string, number>,
): { renderNodes: RenderNode[]; renderEdges: CoverageGraphEdge[] } {
  const byKey = new Map(nodes.map((n) => [n.key, n]));
  const parentOf = new Map<string, string>();
  const childrenOf = new Map<string, string[]>();
  for (const e of edges) {
    if (!byKey.has(e.src) || !byKey.has(e.dst)) continue;
    if (!parentOf.has(e.src)) parentOf.set(e.src, e.dst);
    const arr = childrenOf.get(e.dst);
    if (arr) arr.push(e.src);
    else childrenOf.set(e.dst, [e.src]);
  }

  const renderNodes: RenderNode[] = [];
  const visible = new Set<string>();
  const foldNodes: FoldNode[] = [];

  const queue: string[] = [];
  for (const n of nodes) {
    if (!parentOf.has(n.key)) {
      queue.push(n.key);
      visible.add(n.key);
    }
  }

  for (let qi = 0; qi < queue.length; qi++) {
    const parent = queue[qi];
    const kids = childrenOf.get(parent) ?? [];
    if (kids.length === 0) continue;
    const groups = new Map<Kind, CoverageGraphNode[]>();
    for (const ck of kids) {
      const cn = byKey.get(ck);
      if (!cn) continue;
      const g = groups.get(cn.kind);
      if (g) g.push(cn);
      else groups.set(cn.kind, [cn]);
    }
    for (const [kind, arr] of groups) {
      arr.sort(sortChildren);
      const groupId = `${parent}::${kind}`;
      const shown = expanded.get(groupId) ?? FOLD_LIMIT;
      const visibleChildren = arr.slice(0, shown);
      const hidden = arr.slice(shown);
      for (const c of visibleChildren) {
        if (!visible.has(c.key)) {
          visible.add(c.key);
          queue.push(c.key);
        }
      }
      if (hidden.length > 0) {
        foldNodes.push({ fold: true, key: `fold:${groupId}`, groupId, parentKey: parent, kind, hidden });
      }
    }
  }

  for (const n of nodes) {
    if (visible.has(n.key)) renderNodes.push({ fold: false, key: n.key, kind: n.kind, node: n });
  }
  const renderEdges: CoverageGraphEdge[] = edges.filter((e) => visible.has(e.src) && visible.has(e.dst));
  for (const f of foldNodes) {
    renderNodes.push(f);
    renderEdges.push({ src: f.key, dst: f.parentKey });
  }
  return { renderNodes, renderEdges };
}

// ---------------------------------------------------------------------------
// G6 数据映射。自定义字段放节点顶层（G6 v5 官方 force 示例约定：style/layout 回调直接读 d.<field>）。
// ---------------------------------------------------------------------------
type G6NodeDatum = {
  id: string;
  kind: Kind;
  fold: boolean;
  tested: boolean;
  inScope: boolean;
  lbl: string;
  size: number;
  active: boolean;
  iconSrc: string;
  x: number;
  y: number;
  // G6 v5 reads the initial position from style.x/style.y. Keeping the
  // coordinates on the datum alone makes every node start at (0, 0), after
  // which fitView magnifies one node and hides the rest.
  style: { x: number; y: number };
};

type G6EdgeDatum = { source: string; target: string; active: boolean };

function trunc(s: string, n = 26): string {
  return s.length > n ? `${s.slice(0, n - 1)}…` : s;
}

// 图里的节点文案：组件叶子用后端给的 label（组件名 + 版本），
// 类型分组用 TYPE_META 里的中文名（见 toG6Nodes）。
function graphLabel(n: CoverageGraphNode): string {
  return n.label;
}

// 两层结构（类型分组 → 组件）的静态布局，替代力导向：分组按数据顺序排成一行，
// 每个分组的组件（含折叠节点）自上而下排在该分组正下方，坐标写进 datum 的 style.x/y。
const GROUP_ROW_Y = 96;
const FIRST_CHILD_GAP = 104;
const CHILD_ROW_HEIGHT = 54;
const COLUMN_WIDTH = 180;
const COLUMN_X0 = 90;

function toG6Nodes(
  renderNodes: RenderNode[],
  renderEdges: CoverageGraphEdge[],
  activeKeys: Set<string>,
  ui: UITranslate,
): G6NodeDatum[] {
  // 边是 child → parent；定位只认每个节点的第一条父边。
  const parentOf = new Map<string, string>();
  const childrenOf = new Map<string, string[]>();
  for (const e of renderEdges) {
    if (!parentOf.has(e.src)) parentOf.set(e.src, e.dst);
    const children = childrenOf.get(e.dst);
    if (children) children.push(e.src);
    else childrenOf.set(e.dst, [e.src]);
  }
  const positions = new Map<string, { x: number; y: number }>();
  const yOf = (row: number) => (row === 0 ? GROUP_ROW_Y : GROUP_ROW_Y + FIRST_CHILD_GAP + (row - 1) * CHILD_ROW_HEIGHT);
  // 深度优先：一个分组占一列，后代自上而下依次占行；返回下一个可用行。
  const place = (key: string, x: number, row: number): number => {
    positions.set(key, { x, y: yOf(row) });
    let next = row + 1;
    for (const child of childrenOf.get(key) ?? []) {
      if (!positions.has(child)) next = place(child, x, next);
    }
    return next;
  };
  const roots = renderNodes.filter((rn) => !parentOf.has(rn.key));
  for (const [column, rn] of roots.entries()) place(rn.key, COLUMN_X0 + column * COLUMN_WIDTH, 0);
  return renderNodes.map((rn) => {
    const position = positions.get(rn.key) ?? { x: COLUMN_X0, y: GROUP_ROW_Y };
    const meta = metaOf(rn.kind, ui);
    if (rn.fold) {
      return {
        id: rn.key,
        kind: rn.kind,
        fold: true,
        tested: false,
        inScope: false,
        lbl: ui("screen.d7e8d0b6e2f07c", { v0: rn.hidden.length, v1: meta.label }),
        size: 24,
        active: activeKeys.has(rn.key),
        iconSrc: FOLD_ICON,
        style: { x: position.x, y: position.y },
        ...position,
      };
    }
    const label = rn.node.kind === "component" ? graphLabel(rn.node) || meta.label : meta.label;
    return {
      id: rn.key,
      kind: rn.kind,
      fold: false,
      tested: rn.node.tested,
      inScope: rn.node.in_scope,
      lbl: `${rn.node.tested ? "✓ " : ""}${trunc(label)}`,
      size: meta.size,
      active: activeKeys.has(rn.key),
      iconSrc: KIND_ICON(rn.kind),
      style: { x: position.x, y: position.y },
      ...position,
    };
  });
}

// G6 的类型把自定义字段归在 data 下，但官方 force 示例（及运行时）按顶层读 d.<field>。
// 回调形参用 unknown 满足 G6 签名，内部用 nd() 强转回我们的顶层结构。
const nd = (d: unknown) => d as G6NodeDatum;

// 已测=实色高亮；范围内未测=灰；范围外/折叠=更淡的灰 + 虚线描边。
function nodeFill(d: G6NodeDatum, ui: UITranslate): string {
  if (d.fold) return "#f1f5f9";
  if (!d.inScope) return "#e2e8f0";
  if (d.tested) return metaOf(d.kind, ui).hex;
  return "#94a3b8";
}
function nodeStroke(d: G6NodeDatum): string {
  if (d.active) return "#0f766e";
  if (d.fold || !d.inScope) return "#94a3b8";
  if (d.tested) return "#0f766e";
  return "#64748b";
}

// ---------------------------------------------------------------------------
// 抽屉：组件节点看详情；折叠节点看隐藏列表 + "展示更多"。
// ---------------------------------------------------------------------------
function DetailRow({ label, children }: { label: string; children: React.ReactNode }) {
  if (children === undefined || children === null || children === "") return null;
  return (
    <div className="flex items-start gap-3 py-1 text-sm">
      <span className="text-muted-foreground w-16 shrink-0">{label}</span>
      <span className="text-foreground min-w-0 flex-1 break-words">{children}</span>
    </div>
  );
}

function RefList({ title, items }: { title: string; items: CoverageComponentRef[] }) {
  const { ui } = useUITranslation();

  if (items.length === 0) return null;
  return (
    <div>
      <h4 className="text-muted-foreground mb-1 text-xs font-medium">
        {title}
        {ui("punctuation.da047c04c9")}
        {items.length}
        {ui("punctuation.f2e44c6c95")}
      </h4>
      <div className="flex flex-col gap-1">
        {items.map((r) => (
          <div
            key={`${r.kind}-${r.id}`}
            className="flex flex-wrap items-start gap-2 rounded-md bg-muted/50 px-2 py-1.5 text-xs"
          >
            <span className="shrink-0 font-mono text-muted-foreground">#{r.id}</span>
            {r.state && <span className="shrink-0 text-muted-foreground">{r.state}</span>}
            <span className="min-w-32 flex-1 break-words text-foreground">{r.summary || "—"}</span>
            {r.inherited && r.source_task_id && (
              <Badge variant="outline" className="shrink-0">
                {ui("screen.3afe69a08aa62f")}
                {r.source_task_id} {ui("screen.8feecd4f35005e")}
              </Badge>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}

function AssetSheet({
  node,
  taskId,
  onOpenChange,
}: {
  node: CoverageGraphNode | null;
  taskId: string;
  onOpenChange: (open: boolean) => void;
}) {
  const { ui } = useUITranslation();

  const meta = node ? metaOf(node.kind, ui) : null;
  const Icon = meta?.icon;
  const raw = node ? JSON.stringify(node, null, 2) : "";
  const [refs, setRefs] = React.useState<CoverageComponentRefs | null>(null);

  React.useEffect(() => {
    setRefs(null);
    if (!node?.component_id) return;
    let cancelled = false;
    api
      .taskComponentRefs(taskId, node.component_id)
      .then((r) => {
        if (!cancelled) setRefs(r);
      })
      .catch(() => {
        /* 无关联或出错：不展示该区块 */
      });
    return () => {
      cancelled = true;
    };
  }, [node, taskId]);
  return (
    <Sheet open={node !== null} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 data-[side=right]:sm:max-w-md">
        {node && meta && Icon && (
          <>
            <SheetHeader className="border-b p-4">
              <div className="flex items-center gap-2.5 pr-8">
                <span
                  className={cn("flex size-8 shrink-0 items-center justify-center rounded-lg shadow-sm", meta.iconBg)}
                >
                  <Icon className="size-4 text-white" />
                </span>
                <div className="min-w-0">
                  <SheetTitle className="leading-tight">{meta.label}</SheetTitle>
                  <span className="text-muted-foreground truncate font-mono text-xs" title={node.label}>
                    {node.kind === "component" ? node.label : `${meta.label}分组`}
                  </span>
                </div>
              </div>
            </SheetHeader>
            <ScrollArea className="min-h-0 flex-1">
              <div className="flex w-full min-w-0 flex-col gap-4 p-4">
                <section>
                  <h4 className="text-muted-foreground mb-1 text-xs font-medium">{ui("screen.86de52d1782037")}</h4>
                  <DetailRow label={ui("screen.ba40014ff496f6")}>{meta.label}</DetailRow>
                  <DetailRow label={ui("screen.b89ba5de74e7b1")}>
                    {node.in_scope ? (
                      node.tested ? (
                        <span className="text-emerald-600 dark:text-emerald-400">{ui("screen.b16985a510b4d3")}</span>
                      ) : (
                        <span className="text-neutral-500">{ui("screen.092b520558eff5")}</span>
                      )
                    ) : (
                      <span className="text-neutral-400">{ui("screen.f4636884c807c5")}</span>
                    )}
                  </DetailRow>
                  <DetailRow label="组件ID">
                    {node.component_id ? <span className="font-mono text-xs">{node.component_id}</span> : undefined}
                  </DetailRow>
                </section>
                {refs && (refs.intents.length > 0 || refs.facts.length > 0 || refs.findings.length > 0) && (
                  <section className="flex flex-col gap-3 border-t pt-3">
                    <RefList title={ui("screen.028aff117ec11d")} items={refs.intents} />
                    <RefList title={ui("screen.c341de6ca41c8d")} items={refs.facts} />
                    <RefList title={ui("screen.ae5fdab42543cc")} items={refs.findings} />
                  </section>
                )}
                <section className="border-t pt-3">
                  <h4 className="text-muted-foreground mb-1.5 text-xs font-medium">{ui("screen.17da5eb22d21d6")}</h4>
                  <pre className="bg-muted/50 text-foreground max-w-full overflow-hidden rounded-md border p-3 font-mono text-xs leading-relaxed break-all whitespace-pre-wrap">
                    {raw}
                  </pre>
                </section>
              </div>
            </ScrollArea>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}

function FoldSheet({
  fold,
  onOpenChange,
  onShowMore,
  onPick,
}: {
  fold: FoldNode | null;
  onOpenChange: (open: boolean) => void;
  onShowMore: (groupId: string) => void;
  onPick: (n: CoverageGraphNode) => void;
}) {
  const { ui } = useUITranslation();

  const meta = fold ? metaOf(fold.kind, ui) : null;
  const Icon = meta?.icon;
  return (
    <Sheet open={fold !== null} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex w-full flex-col gap-0 p-0 data-[side=right]:sm:max-w-md">
        {fold && meta && Icon && (
          <>
            <SheetHeader className="border-b p-4">
              <SheetTitle className="text-base">
                {ui("screen.b16342240c9bf7")}
                {meta.label}
                {ui("punctuation.da047c04c9")}
                {fold.hidden.length}
                {ui("punctuation.f2e44c6c95")}
              </SheetTitle>
              <p className="text-muted-foreground text-xs">{ui("screen.d4e2c8f0b28219")}</p>
            </SheetHeader>
            <ScrollArea className="min-h-0 flex-1">
              <div className="flex flex-col gap-1 p-3">
                {fold.hidden.map((n) => (
                  <button
                    key={n.key}
                    type="button"
                    onClick={() => onPick(n)}
                    className="hover:bg-accent flex items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
                  >
                    <span
                      className={cn(
                        "flex size-5 shrink-0 items-center justify-center rounded",
                        n.tested ? meta.iconBg : "bg-neutral-400 dark:bg-neutral-600",
                      )}
                    >
                      <Icon className="size-3 text-white" />
                    </span>
                    <span className="min-w-0 flex-1 truncate font-mono text-xs" title={n.label}>
                      {n.label}
                    </span>
                    {n.tested && <span className="size-1.5 shrink-0 rounded-full bg-emerald-500" />}
                  </button>
                ))}
              </div>
            </ScrollArea>
            <div className="border-t p-3">
              <Button className="w-full" variant="outline" onClick={() => onShowMore(fold.groupId)}>
                {ui("screen.5ca3407cf12bb3")}
                {FOLD_STEP}
                {ui("punctuation.f2e44c6c95")}
              </Button>
            </div>
          </>
        )}
      </SheetContent>
    </Sheet>
  );
}

// ---------------------------------------------------------------------------
function GraphInner({ taskId, coverageEnabled = true }: { taskId: string; coverageEnabled?: boolean }) {
  const { ui, liveUI } = useUITranslation();

  const [data, setData] = React.useState<{
    nodes: CoverageGraphNode[];
    edges: CoverageGraphEdge[];
  } | null>(null);
  const [expanded, setExpanded] = React.useState<Map<string, number>>(new Map());
  const [selectedComponent, setSelectedComponent] = React.useState<CoverageGraphNode | null>(null);
  const [selectedFoldId, setSelectedFoldId] = React.useState<string | null>(null);
  const [activePath, setActivePath] = React.useState<string[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [mapping, setMapping] = React.useState(false);
  const [mappingConversationId, setMappingConversationId] = React.useState<number | null>(null);
  const [componentReportAt, setComponentReportAt] = React.useState<Date | null>(null);
  const [lastSyncedAt, setLastSyncedAt] = React.useState<Date | null>(null);
  const [panelCollapsed, setPanelCollapsed] = React.useState(false);
  const [viewport, setViewport] = React.useState<{ zoom: number; position: [number, number] }>({
    zoom: 1,
    position: [0, 0],
  });

  const containerRef = React.useRef<HTMLDivElement>(null);
  const graphRef = React.useRef<G6Graph | null>(null);
  // click 处理需要最新的 key→RenderNode 映射（G6 事件回调闭包外读 ref）。
  const renderMapRef = React.useRef<Map<string, RenderNode>>(new Map());
  const gDataRef = React.useRef<{ nodes: G6NodeDatum[]; edges: G6EdgeDatum[] }>({
    nodes: [],
    edges: [],
  });
  const graphDataRef = React.useRef<typeof data>(null);
  // 梳理请求序号：切换任务后，上一个任务在途的受理结果作废。
  const mappingRequest = React.useRef(0);

  const isCurrentGraph = React.useCallback((graph: G6Graph | null): graph is G6Graph => {
    return !!graph && graphRef.current === graph && graph.rendered && !graph.destroyed;
  }, []);

  const syncViewport = React.useCallback(
    (graph: G6Graph | null = graphRef.current) => {
      // G6 emits aftertransform while constructing its viewport, before the
      // viewport is assigned to the graph. Only read it after the first render.
      if (!isCurrentGraph(graph)) return;
      const position = graph.getPosition();
      setViewport({ zoom: graph.getZoom(), position: [position[0], position[1]] });
    },
    [isCurrentGraph],
  );

  const resetView = React.useCallback(async () => {
    setActivePath([]);
    setSelectedComponent(null);
    setSelectedFoldId(null);
    const graph = graphRef.current;
    if (!isCurrentGraph(graph)) return;
    try {
      await graph.zoomTo(1);
      if (!isCurrentGraph(graph)) return;
      await graph.fitCenter();
      syncViewport(graph);
    } catch (err) {
      if (isCurrentGraph(graph)) console.error("[coverage-graph] reset:", err);
    }
  }, [isCurrentGraph, syncViewport]);

  const fetchGraph = React.useCallback(() => {
    setLoading(true);
    api
      .taskCoverageGraph(taskId)
      .then((g) => {
        // 组件覆盖度功能关闭(B1)：仍出图(范围内组件/company 关联依旧可见)，但抹平
        // tested 状态——不显示测试进度、不做已测高亮。
        const nodes = coverageEnabled ? (g.nodes ?? []) : (g.nodes ?? []).map((n) => ({ ...n, tested: false }));
        setData({ nodes, edges: g.edges ?? [] });
        graphDataRef.current = { nodes, edges: g.edges ?? [] };
        setLastSyncedAt(new Date());
      })
      .catch(() => {
        /* 保留上一次数据 */
      })
      .finally(() => setLoading(false));
  }, [taskId, coverageEnabled]);

  // 组件梳理（RuoJi6 梳理流程的组件版）：component_mapper 基于本任务的真实组件数据出一份报告，
  // 结果是对话回复、在聊天页阅读，不回写覆盖图。
  const mapComponents = React.useCallback(async () => {
    const request = ++mappingRequest.current;
    setMapping(true);
    setComponentReportAt(null);
    try {
      const run = await api.componentMapping(taskId);
      if (request !== mappingRequest.current) return;
      if (run.conversation_id) setMappingConversationId(run.conversation_id);
      else setMapping(false);
    } catch (e) {
      if (request !== mappingRequest.current) return;
      setMapping(false);
      toast.error((e as Error).message);
    }
  }, [taskId]);

  // 梳理进行中才每 3 秒轮询一次状态（受理成功、拿到会话 id 之后才开始）；结束、卸载或切换任务即停，
  // 迟到的响应按 cancelled 丢弃。
  React.useEffect(() => {
    if (!mappingConversationId) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | null = null;
    const poll = async () => {
      try {
        const status = await api.componentMappingStatus(taskId);
        if (cancelled) return;
        if (!status.running) {
          setMapping(false);
          setComponentReportAt(new Date());
          return;
        }
      } catch {
        // 状态接口暂时不可用：保持转圈，下一轮再校准。
      }
      if (!cancelled) timer = setTimeout(() => void poll(), 3000);
    };
    timer = setTimeout(() => void poll(), 3000);
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
    };
  }, [mappingConversationId, taskId]);

  React.useEffect(() => {
    fetchGraph();
  }, [fetchGraph]);

  // 进入页面 / 切换任务：查一次梳理状态，后台正在梳理就接上进度。
  React.useEffect(() => {
    let cancelled = false;
    mappingRequest.current += 1;
    setMapping(false);
    setMappingConversationId(null);
    setComponentReportAt(null);
    api
      .componentMappingStatus(taskId)
      .then((status) => {
        if (cancelled) return;
        setMapping(status.running);
        setMappingConversationId(status.conversation_id ?? null);
      })
      .catch(() => {
        /* status is best effort; the graph remains usable */
      });
    setActivePath([]);
    setSelectedComponent(null);
    setSelectedFoldId(null);
    return () => {
      cancelled = true;
    };
  }, [taskId]);

  const { renderNodes, renderEdges } = React.useMemo(
    () =>
      data
        ? computeVisible(data.nodes, data.edges, expanded)
        : { renderNodes: [] as RenderNode[], renderEdges: [] as CoverageGraphEdge[] },
    [data, expanded],
  );

  const displayNodes = React.useMemo(() => renderNodes, [renderNodes]);
  const displayNodeKeys = React.useMemo(() => new Set(displayNodes.map((node) => node.key)), [displayNodes]);
  const displayEdges = React.useMemo(
    () => renderEdges.filter((edge) => displayNodeKeys.has(edge.src) && displayNodeKeys.has(edge.dst)),
    [displayNodeKeys, renderEdges],
  );

  // 结构签名：只在可见节点/边集合变化时重建图 + 重跑布局，避免无谓抖动。
  const sig = React.useMemo(
    () =>
      `${displayNodes
        .map((n) => `${n.key}:${n.fold ? "f" : n.node.tested ? "t" : "u"}`)
        .sort()
        .join(",")}|${displayEdges.length}|${activePath.join(",")}|${ui("screen.91610255157661")}`,
    [activePath, displayEdges, displayNodes, ui],
  );

  // 维护 gDataRef + renderMapRef（供事件与图数据应用读取）。
  gDataRef.current = {
    nodes: toG6Nodes(displayNodes, displayEdges, new Set(activePath), ui),
    edges: displayEdges.map((e) => ({
      // The API stores child → parent containment (component → type group). The graph reads
      // top-down from the group to its components, so reverse the visual arrow without
      // changing the source graph or lineage logic.
      source: e.dst,
      target: e.src,
      active: activePath.includes(e.src) && activePath.includes(e.dst),
    })),
  };
  const rmap = new Map<string, RenderNode>();
  for (const rn of displayNodes) rmap.set(rn.key, rn);
  renderMapRef.current = rmap;

  const applyData = React.useCallback(() => {
    const graph = graphRef.current;
    if (!graph || graph.destroyed) return;
    graph.setData(gDataRef.current);
    // render() 异步跑布局;若组件在布局落地前被卸载/销毁,g6 会在已清空的
    // context 上访问 transform 抛错。这是纯 teardown 竞态,吞掉它,不影响功能。
    void graph
      .render()
      .then(() => {
        if (!isCurrentGraph(graph)) return;
        const active = gDataRef.current.nodes.filter((node) => node.active).map((node) => node.id);
        const result = active.length > 0 ? graph.focusElement(active) : graph.fitCenter();
        return result.then(() => syncViewport(graph));
      })
      .catch((err) => {
        if (graphRef.current === graph && !graph.destroyed) console.error("[coverage-graph] render:", err);
      });
  }, [isCurrentGraph, syncViewport]);

  // 建图（一次）。动态 import 避开 SSR/静态导出期的 window 依赖。
  React.useEffect(() => {
    let destroyed = false;
    let graph: G6Graph | null = null;
    const handleViewport = () => syncViewport(graph);
    void (async () => {
      const { Graph } = await import("@antv/g6");
      if (destroyed || !containerRef.current) return;
      graph = new Graph({
        container: containerRef.current,
        autoResize: true,
        // Keep wheel/trackpad zoom within a readable range. Very small zoom
        // values make labels appear to collapse into a single strip; an upper
        // bound also prevents focusElement from pushing the selected node
        // underneath the overlay panel.
        zoomRange: [0.35, 3],
        // The graph centers itself after rendering; the canvas stays transparent.
        background: "transparent",
        node: {
          style: {
            size: (d: unknown) => nd(d).size,
            fill: (d: unknown) => nodeFill(nd(d), liveUI),
            stroke: (d: unknown) => nodeStroke(nd(d)),
            lineWidth: (d: unknown) => (nd(d).fold || !nd(d).inScope ? 1 : nd(d).tested ? 3 : 1.5),
            lineDash: (d: unknown) => (nd(d).fold || !nd(d).inScope ? [3, 3] : [0]),
            iconSrc: (d: unknown) => nd(d).iconSrc,
            iconWidth: (d: unknown) => Math.max(12, nd(d).size * 0.55),
            iconHeight: (d: unknown) => Math.max(12, nd(d).size * 0.55),
            labelText: (d: unknown) => nd(d).lbl,
            labelFontSize: 10,
            labelPlacement: "bottom",
            labelFill: "#475569",
            labelBackground: true,
            labelBackgroundFill: "rgba(255,255,255,0.75)",
            labelBackgroundRadius: 3,
            labelPadding: [1, 3],
            opacity: (d: unknown) => (gDataRef.current.nodes.some((node) => node.active) && !nd(d).active ? 0.5 : 1),
          },
        },
        edge: {
          style: {
            stroke: (d: unknown) => ((d as G6EdgeDatum).active ? "#0f766e" : "#cbd5e1"),
            lineWidth: (d: unknown) => ((d as G6EdgeDatum).active ? 2.5 : 1),
            opacity: (d: unknown) =>
              gDataRef.current.edges.some((edge) => edge.active) && !(d as G6EdgeDatum).active ? 0.18 : 1,
            endArrow: true,
          },
        },
        behaviors: ["drag-element", "drag-canvas", "zoom-canvas"],
      });
      graph.on("aftertransform", handleViewport);
      graph.on("afterresize", handleViewport);
      graph.on("node:click", (evt: unknown) => {
        const currentGraph = graph;
        if (!isCurrentGraph(currentGraph)) return;
        const id = (evt as { target?: { id?: string } }).target?.id;
        if (!id) return;
        const rn = renderMapRef.current.get(id);
        if (!rn) return;
        if (rn.fold) {
          setSelectedFoldId(rn.key);
          return;
        }
        setSelectedComponent(rn.node);
        const parents = new Map<string, string>();
        for (const edge of graphDataRef.current?.edges ?? []) {
          if (!parents.has(edge.src)) parents.set(edge.src, edge.dst);
        }
        const lineage: string[] = [];
        let cursor: string | undefined = rn.node.key;
        while (cursor && !lineage.includes(cursor)) {
          lineage.push(cursor);
          cursor = parents.get(cursor);
        }
        setActivePath(lineage);
        void currentGraph
          .focusElement(lineage)
          .then(() => syncViewport(currentGraph))
          .catch((err) => {
            if (isCurrentGraph(currentGraph)) console.error("[coverage-graph] focus:", err);
          });
      });
      graphRef.current = graph;
      applyData();
    })().catch((err) => {
      if (!destroyed) console.error("[coverage-graph] initialize:", err);
    });
    return () => {
      destroyed = true;
      // Invalidate the instance before destroy emits events or clears its
      // runtime. Pending operations must never read a replacement instance.
      if (graphRef.current === graph) graphRef.current = null;
      graph?.off("aftertransform", handleViewport);
      graph?.off("afterresize", handleViewport);
      // 先停布局再销毁:尽量缩短"布局在飞、context 被清空"的竞态窗口。
      try {
        graph?.stopLayout();
      } catch {
        /* 图可能尚未建成或已无布局上下文 */
      }
      if (graph && !graph.destroyed) graph.destroy();
    };
  }, [applyData, isCurrentGraph, syncViewport, liveUI]);

  // 可见集合变化 → 重新灌数据 + 布局。sig 只作为重排触发器（applyData 读 gDataRef）。
  // biome-ignore lint/correctness/useExhaustiveDependencies: sig 是刻意的重排触发依赖
  React.useEffect(() => {
    applyData();
  }, [sig, applyData]);

  const showMore = React.useCallback((groupId: string) => {
    setExpanded((prev) => {
      const m = new Map(prev);
      m.set(groupId, (m.get(groupId) ?? FOLD_LIMIT) + FOLD_STEP);
      return m;
    });
  }, []);

  const selectedFold =
    selectedFoldId != null
      ? ((renderNodes.find((n) => n.fold && n.key === selectedFoldId) as FoldNode | undefined) ?? null)
      : null;
  React.useEffect(() => {
    if (selectedFoldId != null && !selectedFold) setSelectedFoldId(null);
  }, [selectedFoldId, selectedFold]);

  const presentKinds = React.useMemo(() => {
    const set = new Set<string>();
    let hasLeaf = false;
    for (const n of data?.nodes ?? []) {
      if (n.kind === "component") hasLeaf = true;
      else set.add(n.kind);
    }
    const list = Array.from(set);
    if (hasLeaf) list.push("component");
    return list;
  }, [data]);
  const total = data?.nodes.length ?? 0;
  const tested = data?.nodes.filter((n) => n.in_scope && n.tested).length ?? 0;
  const inScope = data?.nodes.filter((n) => n.in_scope).length ?? 0;

  return (
    <div className="relative h-full w-full overflow-hidden bg-slate-100/80 dark:bg-slate-950/30">
      <div className="pointer-events-none absolute top-3 left-4 z-0">
        <div className="text-foreground/80 text-sm font-semibold">{ui("screen.1b1878ef15e2dd")}</div>
        <div className="text-muted-foreground mt-0.5 text-[11px]">{ui("screen.e55034530fb968")}</div>
      </div>
      <div ref={containerRef} className="relative z-10 h-full w-full pt-12" />

      {/* 图例 + 统计 + 刷新（叠加层） */}
      <div
        className={cn(
          "bg-card/95 pointer-events-auto absolute bottom-3 left-3 z-20 rounded-lg border shadow-sm backdrop-blur",
          panelCollapsed
            ? "flex items-center gap-2 px-2.5 py-2 text-xs"
            : "flex w-[min(480px,calc(100%-1.5rem))] max-h-[calc(100%-1.5rem)] flex-col gap-2.5 overflow-auto p-3 text-xs",
        )}
      >
        <div className="flex items-center justify-between gap-3">
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <span className="flex size-7 shrink-0 items-center justify-center rounded-md bg-violet-100 text-violet-700 dark:bg-violet-950/60 dark:text-violet-300">
              <Waypoints className="size-4" />
            </span>
            <div className="min-w-0 flex-1">
              <div className="text-foreground truncate font-medium">{ui("screen.1b1878ef15e2dd")}</div>
              <div className="text-muted-foreground truncate text-[11px]">
                {loading
                  ? ui("screen.acb517b5bd9e43")
                  : lastSyncedAt
                    ? ui("screen.3207729eeb3065", {
                        v0: lastSyncedAt.toLocaleTimeString(ui("screen.91610255157661"), {
                          hour: "2-digit",
                          minute: "2-digit",
                        }),
                      })
                    : ui("screen.86a58a759bc19b")}
              </div>
            </div>
          </div>
          {total > 0 ? (
            <span className="text-muted-foreground whitespace-nowrap">
              {ui("screen.166f5a8e8ab338")}
              <span className="text-foreground font-semibold tabular-nums">{inScope}</span>
              {coverageEnabled && (
                <>
                  {" "}
                  {ui("screen.1d9f3033dc8842")}{" "}
                  <span className="font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">{tested}</span>
                </>
              )}
            </span>
          ) : (
            <span className="text-muted-foreground">
              {loading ? ui("screen.4927a53bcc886a") : ui("screen.14bacb60e1be7c")}
            </span>
          )}
          {!panelCollapsed && (
            <div className="flex shrink-0 items-center gap-1">
              <Button
                variant="ghost"
                size="sm"
                className="h-7 gap-1.5 px-2"
                onClick={() => setPanelCollapsed(true)}
                title={ui("screen.90bb34c2f1de36")}
              >
                <ChevronDown className="size-3.5" />
                <span className="hidden sm:inline">{ui("screen.afd4b783536b82")}</span>
              </Button>
              <Button
                variant="ghost"
                size="sm"
                className="h-7 gap-1.5 px-2"
                onClick={() => void resetView()}
                title={ui("screen.764aba1c4a9d94")}
              >
                <RotateCcw className="size-3.5" />
                <span className="hidden sm:inline">{ui("screen.764aba1c4a9d94")}</span>
              </Button>
              <Button
                variant="ghost"
                size="icon"
                className="size-6"
                onClick={fetchGraph}
                title={ui("screen.aee88743413144")}
              >
                <RefreshCw className={cn("size-3.5", loading && "animate-spin")} />
              </Button>
            </div>
          )}
          {panelCollapsed && (
            <Button
              variant="ghost"
              size="sm"
              className="h-7 gap-1 px-2"
              onClick={() => setPanelCollapsed(false)}
              title={ui("screen.41457ebc161b87")}
            >
              <ChevronUp className="size-3.5" />
              <span className="hidden sm:inline">{ui("screen.00bd3960fea8ea")}</span>
            </Button>
          )}
        </div>
        {!panelCollapsed && (
          <>
            {/* 组件梳理：按钮 + 状态 + 报告入口（报告是梳理 Agent 的会话，去聊天页阅读） */}
            <div className="flex flex-wrap items-center gap-2 border-border/60 border-t pt-2">
              <Button
                variant="outline"
                size="sm"
                className="h-7 gap-1.5 px-2"
                onClick={() => void mapComponents()}
                disabled={mapping}
              >
                {mapping ? <Loader2 className="size-3.5 animate-spin" /> : <ListTree className="size-3.5" />}
                {mapping ? ui("screen.cf9079024e9792") : ui("screen.37dd04fdcec205")}
              </Button>
              <span className="min-w-0 flex-1 truncate text-muted-foreground">
                {mapping && ui("screen.cf9079024e9792")}
                {!mapping &&
                  componentReportAt &&
                  ui("screen.547357026293fb", {
                    v0: componentReportAt.toLocaleTimeString(ui("screen.91610255157661"), {
                      hour: "2-digit",
                      minute: "2-digit",
                    }),
                  })}
              </span>
              {mappingConversationId !== null && (
                <Button asChild variant="link" size="sm" className="h-7 px-2 text-xs">
                  <Link
                    href={withFrom(
                      `/chat?c=${mappingConversationId}`,
                      `/function/tasks/detail?id=${encodeURIComponent(taskId)}&tab=coverage-graph`,
                    )}
                  >
                    {ui("screen.0b09358ae55a28")}
                  </Link>
                </Button>
              )}
            </div>
            <div className="flex flex-wrap gap-x-3 gap-y-1.5">
              {presentKinds.map((k) => {
                const m = metaOf(k, ui);
                const Icon = m.icon;
                return (
                  <span key={k} className="text-foreground inline-flex items-center gap-1.5">
                    <span className={cn("flex size-4 items-center justify-center rounded", m.iconBg)}>
                      <Icon className="size-2.5 text-white" />
                    </span>
                    {m.label}
                  </span>
                );
              })}
            </div>
            <div className="border-border/60 text-muted-foreground flex flex-wrap gap-x-3 gap-y-1.5 border-t pt-2">
              {coverageEnabled && (
                <>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="flex size-3 items-center justify-center rounded-full bg-emerald-600 text-[9px] font-bold text-white">
                      ✓
                    </span>{" "}
                    {ui("screen.f3a3e321ac9b0e")}
                  </span>
                  <span className="inline-flex items-center gap-1.5">
                    <span className="size-3 rounded-full bg-neutral-400" /> {ui("screen.c3eb5da0453e40")}
                  </span>
                </>
              )}
              <span className="inline-flex items-center gap-1.5">
                <span className="size-3 rounded-full border border-dashed border-neutral-400 bg-neutral-200" />{" "}
                {ui("screen.36abf5f859f151")}
              </span>
            </div>
            <p className="text-muted-foreground/80 border-border/60 border-t pt-2 leading-relaxed">
              {ui("screen.a6f0e728f0e6e7")}
            </p>
          </>
        )}
      </div>

      {selectedComponent && activePath.length > 0 && data && (
        <div className="bg-card/95 pointer-events-auto absolute top-3 right-3 z-20 w-[min(310px,calc(100%-2rem))] rounded-lg border p-3 shadow-sm backdrop-blur">
          <div className="flex items-start justify-between gap-3">
            <div>
              <div className="text-foreground text-sm font-semibold">{ui("screen.fc76a37a8a6265")}</div>
              <div className="text-muted-foreground mt-0.5 text-[11px]">{ui("screen.53bd9290102ee6")}</div>
            </div>
            <Button
              variant="ghost"
              size="sm"
              className="h-7 px-2 text-xs"
              onClick={() => {
                setActivePath([]);
                void resetView();
              }}
            >
              {ui("screen.69b351c5d2dd33")}
            </Button>
          </div>
          <div className="mt-3 flex flex-col gap-1.5">
            {[...activePath].reverse().map((key, index, path) => {
              const node = data.nodes.find((item) => item.key === key);
              if (!node) return null;
              const meta = metaOf(node.kind, ui);
              return (
                <React.Fragment key={key}>
                  <div className="flex min-w-0 items-center gap-2 rounded-md bg-muted/60 px-2 py-1.5 text-xs">
                    <span className={cn("size-2 shrink-0 rounded-full", meta.iconBg)} />
                    <span className="shrink-0 text-muted-foreground">{meta.label}</span>
                    <span className="min-w-0 flex-1 truncate font-mono" title={node.label}>
                      {node.label}
                    </span>
                  </div>
                  {index < path.length - 1 && <div className="text-muted-foreground pl-3 text-[10px]">↓</div>}
                </React.Fragment>
              );
            })}
          </div>
        </div>
      )}

      <AssetSheet node={selectedComponent} taskId={taskId} onOpenChange={(o) => !o && setSelectedComponent(null)} />
      <FoldSheet
        fold={selectedFold}
        onOpenChange={(o) => !o && setSelectedFoldId(null)}
        onShowMore={showMore}
        onPick={(n) => {
          setSelectedFoldId(null);
          setSelectedComponent(n);
        }}
      />
    </div>
  );
}

export function CoverageGraphTab({ taskId, coverageEnabled = true }: { taskId: string; coverageEnabled?: boolean }) {
  return (
    <Card>
      <CardContent className="p-0">
        <div className="h-[72vh] w-full overflow-hidden rounded-xl">
          <GraphInner taskId={taskId} coverageEnabled={coverageEnabled} />
        </div>
      </CardContent>
    </Card>
  );
}
