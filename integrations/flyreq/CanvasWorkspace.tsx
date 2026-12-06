"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { Clock, Star, MoreHorizontal, LayoutGrid, Layers, Plus, Trash2, Upload } from "lucide-react";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { CanvasEditor } from "./CanvasEditor";
import { CanvasThumbnail } from "./components/canvas-thumbnail";
import { useCanvasStore } from "./stores/use-canvas-store";
import { exportCanvasProjects, importCanvasProjectsFromZip } from "./utils/canvas-export";

type CanvasWorkspaceProps = {
  onConfigureApiKey: () => void;
  showToast: (message: string, type: "success" | "error" | "info") => void;
  showPromptGallery?: boolean;
};

type SortMode = "updated" | "created" | "name";
const tags = ["项目方案", "创意灵感", "设计稿", "其他"] as const;
type Category = "all" | "recent" | "favorites" | "trash" | typeof tags[number];

const SORT_OPTIONS: { value: SortMode; label: string }[] = [
  { value: "updated", label: "最近修改" },
  { value: "created", label: "创建时间" },
  { value: "name", label: "名称" },
];

/** 渲染无限画布项目列表或当前画布编辑器。
 * @param props 画布配置、API Key 配置回调及提示消息回调。
 * @returns 画布工作区界面。
 */
export function CanvasWorkspace({ onConfigureApiKey, showToast, showPromptGallery }: CanvasWorkspaceProps) {
  const hydrated = useCanvasStore((state) => state.hydrated);
  const storedProjects = useCanvasStore((state) => state.projects);
  const projects = useMemo(() => storedProjects.filter(project => !project.archived), [storedProjects]);
  const archived = useMemo(() => storedProjects.filter(project => project.archived), [storedProjects]);
  const setLibraryFields = useCanvasStore(state => state.setLibraryFields);
  const createProject = useCanvasStore((state) => state.createProject);
  const renameProject = useCanvasStore((state) => state.renameProject);
  const deleteProjects = useCanvasStore((state) => state.deleteProjects);
  const importProject = useCanvasStore((state) => state.importProject);

  const [activeProjectId, setActiveProjectId] = useState<string | null>(null);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingTitle, setEditingTitle] = useState("");
  const [deleteId, setDeleteId] = useState<string | null>(null);
  const [sortMode, setSortMode] = useState<SortMode>("updated");
  const [mounted, setMounted] = useState(false);
  const importInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const id = requestAnimationFrame(() => setMounted(true));
    return () => cancelAnimationFrame(id);
  }, []);

  const [category, setCategory] = useState<Category>("all");
  const categories = [
    { key: "all", label: "全部画布", Icon: LayoutGrid, count: projects.length },
    { key: "recent", label: "最近打开", Icon: Clock, count: projects.filter(p => p.lastOpenedAt).length },
    { key: "favorites", label: "我的收藏", Icon: Star, count: projects.filter(p => p.favorite).length },
    { key: "trash", label: "回收站", Icon: Trash2, count: archived.length },
  ] as const;
  const sortedProjects = useMemo(() => {
    if (category === "recent") return projects.filter(p => p.lastOpenedAt).sort((a,b) => b.lastOpenedAt!.localeCompare(a.lastOpenedAt!));
    const list = category === "trash" ? [...archived] : projects.filter(p => category === "all" || (category === "favorites" ? p.favorite : (p.tag || "其他") === category));
    if (sortMode === "name") list.sort((a, b) => a.title.localeCompare(b.title, "zh"));
    else if (sortMode === "created") list.sort((a, b) => b.createdAt.localeCompare(a.createdAt));
    else list.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
    return list;
  }, [projects, archived, sortMode, category]);

  function openCanvas(id: string) {
    useCanvasStore.getState().markOpened(id);
    setActiveProjectId(id);
  }
  if (activeProjectId) {
    return (
      <div className="relative h-full min-h-[70vh] w-full overflow-hidden rounded-2xl border border-border bg-card">
        <CanvasEditor projectId={activeProjectId} onBack={() => setActiveProjectId(null)} onRequireApiKey={onConfigureApiKey} showToast={showToast} showPromptGallery={showPromptGallery} />
      </div>
    );
  }

  const handleImport = async (file: File) => {
    try {
      const imported = await importCanvasProjectsFromZip(file);
      imported.forEach((project) => importProject(project));
      showToast(`已导入 ${imported.length} 个画布`, "success");
    } catch {
      showToast("导入失败，请确认是导出的画布 zip", "error");
    }
  };

  return (
    <div className="studio-canvas-list space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-lg font-semibold tracking-tight">无限画布</h2>
        </div>
        <div className="flex items-center gap-2">
          {projects.length > 0 && category !== "recent" && (
            <Select<SortMode> value={sortMode} onValueChange={setSortMode} options={SORT_OPTIONS} size="sm" contentClassName="min-w-32" />
          )}
          <input ref={importInputRef} type="file" accept=".zip" hidden onChange={(event) => { const file = event.target.files?.[0]; if (file) void handleImport(file); event.target.value = ""; }} />
          <Button variant="outline" size="sm" onClick={() => importInputRef.current?.click()}>
            <Upload className="size-4" />
            导入
          </Button>
          <Button size="sm" onClick={() => openCanvas(createProject())}>
            <Plus className="size-4" />
            新建画布
          </Button>
        </div>
      </div>

      <div className="studio-canvas-library">
      <nav className="studio-canvas-order" aria-label="画布分类">
        {categories.map(({ key, label, Icon, count }) => (
          <button type="button" key={key} aria-pressed={category === key} onClick={() => setCategory(key)}>
            <Icon size={16} aria-hidden />{label}<span>{count}</span>
          </button>
        ))}
        <details open className="studio-canvas-tags">
          <summary>标签</summary>
          {tags.map((tag, index) => <button key={tag} type="button" aria-pressed={category === tag} onClick={() => setCategory(tag)}>
            <i style={{backgroundColor: ["#56aaff", "#73dcb7", "#af8bf5", "#ffa348"][index]}} />{tag}
            <span>{projects.filter(p => (p.tag || "其他") === tag).length}</span>
          </button>)}
        </details>
      </nav>
      {!mounted || !hydrated ? (
        <div className="grid place-items-center rounded-2xl border border-dashed border-border py-16 text-sm text-muted-foreground">加载中…</div>
      ) : category !== "all" && !sortedProjects.length ? (
        <div className="rounded-2xl border border-dashed py-16 text-center text-sm text-muted-foreground">{category === "trash" ? "回收站为空" : "此分类暂无画布"}</div>
      ) : sortedProjects.length === 0 ? (
        <button
          type="button"
          onClick={() => openCanvas(createProject())}
          className="flex w-full flex-col items-center justify-center gap-2 rounded-2xl border border-dashed border-border py-16 text-sm text-muted-foreground transition-colors hover:border-primary/50 hover:text-foreground"
        >
          <Layers className="size-8" />
          还没有画布，点击新建第一个
        </button>
      ) : (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {sortedProjects.map((project) => (
            <div key={project.id} className={cn("group flex flex-col gap-2 rounded-2xl border border-border bg-card p-3 shadow-sm transition-colors hover:border-primary/40")}>
              <button type="button" disabled={project.archived} className="block w-full" aria-label="打开画布" onClick={() => openCanvas(project.id)}>
                <CanvasThumbnail nodes={project.nodes} connections={project.connections} />
              </button>

              {editingId === project.id ? (
                <form
                  onSubmit={(event) => {
                    event.preventDefault();
                    renameProject(project.id, editingTitle);
                    setEditingId(null);
                  }}
                >
                  <Input autoFocus value={editingTitle} onChange={(event) => setEditingTitle(event.target.value)} onBlur={() => { renameProject(project.id, editingTitle); setEditingId(null); }} />
                </form>
              ) : (
                <button type="button" className="w-full rounded-md text-left transition-colors hover:text-primary" title="点击重命名" onClick={() => { setEditingId(project.id); setEditingTitle(project.title); }}>
                  <span className="line-clamp-1 font-medium">{project.title}</span>
                </button>
              )}

              <div className="studio-canvas-card-footer">
                <Clock size={16} aria-hidden />
                <time dateTime={project.updatedAt}>{new Date(project.updatedAt).toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" })}</time>
                <DropdownMenu>
                  <DropdownMenuTrigger aria-label="画布操作"><MoreHorizontal size={20} /></DropdownMenuTrigger>
                  <DropdownMenuContent align="end">
                    {project.archived ? <>
                      <DropdownMenuItem onClick={() => setLibraryFields(project.id, {archived: false})}>还原画布</DropdownMenuItem>
                      <DropdownMenuItem onClick={() => setDeleteId(project.id)}>永久删除</DropdownMenuItem>
                    </> : <>
                      <DropdownMenuItem onClick={() => openCanvas(project.id)}>打开画布</DropdownMenuItem>
                      <DropdownMenuItem onClick={() => useCanvasStore.getState().toggleFavorite(project.id)}>{project.favorite ? "取消收藏" : "收藏画布"}</DropdownMenuItem>
                      <DropdownMenuItem onClick={() => void exportCanvasProjects([project], project.title || "无限画布")}>导出</DropdownMenuItem>
                      <DropdownMenuItem onClick={() => setLibraryFields(project.id, {archived: true})}>移入回收站</DropdownMenuItem>
                      <DropdownMenuSeparator />
                      {tags.map(tag => <DropdownMenuItem key={tag} onClick={() => setLibraryFields(project.id, {tag})}>{tag}{(project.tag || "其他") === tag && " ✓"}</DropdownMenuItem>)}
                    </>}
                  </DropdownMenuContent>
                </DropdownMenu>
              </div>
            </div>
          ))}
        </div>
      )}

      </div>
      <Dialog open={Boolean(deleteId)} onOpenChange={(open) => !open && setDeleteId(null)}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>删除画布</DialogTitle>
          </DialogHeader>
          <p className="text-sm text-muted-foreground">删除后无法恢复（图片也会从本地清理）。确定删除该画布吗？</p>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleteId(null)}>
              取消
            </Button>
            <Button
              variant="destructive"
              onClick={() => {
                if (deleteId) deleteProjects([deleteId]);
                setDeleteId(null);
              }}
            >
              删除
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
