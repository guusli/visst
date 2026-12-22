import { type SankeyLink, type SankeyNode, sankey, sankeyCenter, sankeyLinkHorizontal } from "d3-sankey";
import { useId, useLayoutEffect, useRef, useState } from "react";
import { sankeyLabelOnRight } from "utils/sankey_align";
import { hiddenSankeyLabels } from "utils/sankey_labels";
import { withoutSankeySubcategories } from "utils/sankey_subcategories";
import { Link } from "wouter";
import type { Dashboard } from "./api";
import { transactionsPath } from "./dashboard";
import { formatMoney } from "./format";

type Cashflow = Dashboard["cashflow"];
type NodeData = Cashflow["nodes"][number];
type LinkData = Omit<Cashflow["links"][number], "source" | "target" | "value">;
type Node = SankeyNode<NodeData, LinkData>;
type Flow = SankeyLink<NodeData, LinkData>;

const HEIGHT = 400;
const MARGIN = 16;
// Five columns on a phone leave too little room for labels.
const SUBCATEGORY_MIN_WIDTH = 640;

const linkPath = sankeyLinkHorizontal<NodeData, LinkData>();

function layout(cashflow: Cashflow, width: number) {
  const data: Cashflow = width < SUBCATEGORY_MIN_WIDTH ? withoutSankeySubcategories(cashflow) : cashflow;
  const gaps = Math.max(data.nodes.length - 1, 1);
  const padding = Math.max(4, Math.min(20, Math.floor(((HEIGHT - MARGIN * 2) * 0.4) / gaps)));

  return sankey<NodeData, LinkData>()
    .nodeAlign(sankeyCenter)
    .nodeWidth(15)
    .nodePadding(padding)
    .extent([
      [MARGIN, MARGIN],
      [width - MARGIN, HEIGHT - MARGIN],
    ])({ nodes: data.nodes.map((node) => ({ ...node })), links: data.links.map((link) => ({ ...link })) });
}

export function CashflowChart({ dashboard: { cashflow, currency, period } }: { dashboard: Dashboard }) {
  const container = useRef<HTMLElement>(null);
  const [width, setWidth] = useState(0);
  const [active, setActive] = useState<string>();
  const gradientId = useId();

  useLayoutEffect(() => {
    const element = container.current;
    if (!element) return;
    const observer = new ResizeObserver(() => setWidth(element.clientWidth));
    observer.observe(element);
    setWidth(element.clientWidth);
    return () => observer.disconnect();
  }, []);

  if (width === 0) return <figure ref={container} style={{ height: HEIGHT }} />;

  const { nodes, links } = layout(cashflow, width);
  const labelOnRight: (node: Node) => boolean = sankeyLabelOnRight(nodes, width);
  // Label width is estimated at 6.5px a character, which errs on hiding.
  const labelBoxes = new Map(
    nodes.map((node) => {
      const boxWidth = Math.max(node.name.length, formatMoney(node.value ?? 0, currency).length) * 6.5;
      const x = labelOnRight(node) ? (node.x1 ?? 0) + 6 : (node.x0 ?? 0) - 6 - boxWidth;
      return [node.index, { x, y: ((node.y0 ?? 0) + (node.y1 ?? 0)) / 2 - 14, width: boxWidth, height: 28 }];
    }),
  );
  const hidden: Set<number | undefined> = hiddenSankeyLabels(nodes, { height: HEIGHT, minSpacing: 28, labelBoxes });
  const touches = (link: Flow) => active === (link.source as Node).id || active === (link.target as Node).id;
  const shown = (node: Node) =>
    !active || active === node.id || [...(node.sourceLinks ?? []), ...(node.targetLinks ?? [])].some(touches);

  return (
    <figure ref={container} aria-label="Cash flow by category">
      {/* biome-ignore lint/a11y/noSvgWithoutTitle: the figure names it, and a title would show as a tooltip everywhere */}
      <svg width={width} height={HEIGHT} className="block">
        <defs>
          {links.map((link, index) => {
            const [source, target] = [link.source as Node, link.target as Node];
            return (
              // biome-ignore lint/suspicious/noArrayIndexKey: a link is only known by its position
              <linearGradient key={index} id={`${gradientId}${index}`} gradientUnits="userSpaceOnUse" x1={source.x1} x2={target.x0}>
                <stop offset="0%" stopColor={source.color} stopOpacity={0.15} />
                <stop offset="100%" stopColor={target.color} stopOpacity={0.15} />
              </linearGradient>
            );
          })}
        </defs>
        <g fill="none">
          {links.map((link, index) => (
            <path
              key={`${(link.source as Node).id}-${(link.target as Node).id}`}
              d={linkPath(link) ?? undefined}
              stroke={`url(#${gradientId}${index})`}
              strokeWidth={Math.max(1, link.width ?? 0)}
              className="transition-opacity"
              opacity={!active || touches(link) ? 1 : 0.3}
            />
          ))}
        </g>
        {nodes.map((node) => {
          const { x0 = 0, x1 = 0, y0 = 0, y1 = 0 } = node;
          const right = labelOnRight(node);
          const amount = formatMoney(node.value ?? 0, currency);
          const content = (
            <g
              key={node.id}
              className="transition-opacity"
              opacity={shown(node) ? 1 : 0.4}
              onPointerEnter={() => setActive(node.id)}
              onPointerLeave={() => setActive(undefined)}
            >
              <title>{`${node.name}: ${amount} (${node.percentage}%)`}</title>
              <rect x={x0} y={y0} width={x1 - x0} height={Math.max(1, y1 - y0)} rx={Math.min(4, (y1 - y0) / 2)} fill={node.color} />
              {(!hidden.has(node.index) || active === node.id) && (
                <text
                  y={(y0 + y1) / 2}
                  dy="-0.2em"
                  textAnchor={right ? "start" : "end"}
                  className="pointer-events-none fill-current font-medium text-xs"
                >
                  <tspan x={right ? x1 + 6 : x0 - 6}>{node.name}</tspan>
                  <tspan x={right ? x1 + 6 : x0 - 6} dy="1.2em" className="privacy-sensitive text-[0.65rem] text-secondary">
                    {amount}
                  </tspan>
                </text>
              )}
            </g>
          );
          return node.category_id ? (
            <Link
              key={node.id}
              href={transactionsPath(node.category_id, period)}
              aria-label={`${node.name}: ${amount}`}
              onFocus={() => setActive(node.id)}
              onBlur={() => setActive(undefined)}
            >
              {content}
            </Link>
          ) : (
            content
          );
        })}
      </svg>
    </figure>
  );
}
