"use client";

import { useEffect, useState } from "react";
import { resolveImageUrl } from "../lib/image-storage";
import { cn } from "@/lib/utils";
import type { CanvasConnection, CanvasNodeData } from "../types";

interface Props {
  nodes: CanvasNodeData[];
  connections?: CanvasConnection[];
  className?: string;
}

const colors = {
  image: "#398f91",
  text: "#5180c7",
  config: "#7861ae",
  textAnnotation: "#b49245",
};

function NodeImage({ node }: { node: CanvasNodeData }) {
  const key = node.metadata?.storageKey;
  const fallback = node.metadata?.content;
  const [source, setSource] = useState("");
  useEffect(() => {
    let active = true;
    setSource("");
    const local = fallback?.startsWith("data:image/") ? fallback : "";
    resolveImageUrl(key, local).then(url => {
      if (active) setSource(url || local);
    }).catch(() => {
      if (active) setSource(local);
    });
    return () => { active = false; };
  }, [key, fallback]);
  return source ? <image href={source} x="4%" y="26%" width="92%" height="69%" preserveAspectRatio="xMidYMid meet" /> : null;
}

export function CanvasThumbnail({ nodes, connections = [], className }: Props) {
  const frame = cn("relative aspect-[3/2] w-full overflow-hidden rounded-xl border border-border bg-muted/40", className);
  if (!nodes.length) {
    return <div className={frame}><span className="absolute inset-0 grid place-items-center text-xs text-muted-foreground">画布为空</span></div>;
  }

  const byId = new Map(nodes.map(node => [node.id, node]));
  let left = Infinity, top = Infinity, right = -Infinity, bottom = -Infinity;
  for (const { position, width, height } of nodes) {
    left = Math.min(left, position.x);
    top = Math.min(top, position.y);
    right = Math.max(right, position.x + width);
    bottom = Math.max(bottom, position.y + height);
  }
  const padding = Math.max(16, Math.max(right - left, bottom - top) * 0.05);
  const bounds = [left - padding, top - padding, right - left + padding * 2, bottom - top + padding * 2];
  return <div className={frame}>
    <svg viewBox={bounds.join(" ")} className="absolute inset-0 size-full" aria-hidden="true">
      {connections.map(edge => {
        const from = byId.get(edge.fromNodeId);
        const to = byId.get(edge.toNodeId);
        if (!from || !to) return null;
        const x1 = from.position.x + from.width, y1 = from.position.y + from.height / 2;
        const x2 = to.position.x, y2 = to.position.y + to.height / 2;
        const bend = Math.max(25, Math.abs(x2 - x1) / 2);
        return <path key={edge.id} d={`M ${x1} ${y1} C ${x1+bend} ${y1}, ${x2-bend} ${y2}, ${x2} ${y2}`}
          fill="none" stroke="var(--primary)" strokeWidth="1.3" vectorEffect="non-scaling-stroke" />;
      })}
      {nodes.map(node => <svg key={node.id} x={node.position.x} y={node.position.y} width={node.width} height={node.height}>
        <rect width="100%" height="100%" rx="8" fill="var(--card)" stroke={colors[node.type]} strokeWidth="2" />
        <rect x="4%" y="9%" width="5%" height="9%" rx="2" fill={colors[node.type]} />
        <text x="12%" y="17%" fontSize={Math.min(17,node.height * .1)} fill="var(--foreground)">{node.title}</text>
        <rect x="4%" y="26%" width="92%" height="69%" rx="5" fill={colors[node.type]} opacity=".14" />
        {node.type === "image" && <NodeImage node={node} />}
      </svg>)}
    </svg>
  </div>;
}
