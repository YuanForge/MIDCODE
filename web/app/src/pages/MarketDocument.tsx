import { useLayoutEffect, useRef } from 'react'

export const marketPicture = /^!\[图片\]\(((?:https?:\/\/|\/uploads\/)[^\s)]+)\)$/
const hints: Record<string,string> = {
  项目需求: '希望解决什么问题？',
  交付与验收: '需要交付什么、何时交付、怎样算完成？',
  专业技能: '你擅长哪些工作，熟悉哪些工具？',
  工作经历: '写下工作时间、团队或岗位，以及主要职责。',
  项目经历与作品: '介绍项目、个人贡献和成果，可以把作品图片拖到这里。',
}

function serialize(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) return node.textContent || ''
  if (node instanceof HTMLImageElement) return '\n![图片]('+node.src+')\n'
  if (node instanceof HTMLBRElement) return '\n'
  const text = Array.from(node.childNodes, serialize).join('')
  return node instanceof HTMLElement && /^(P|DIV|H3)$/.test(node.tagName) ? text+'\n' : text
}

export function MarketDocument({body, disabled, onChange, upload}:{
  body:string; disabled:boolean; onChange:(value:string)=>void; upload:(files:File[])=>void
}){
  const root=useRef<HTMLDivElement>(null)
  const last=useRef<string | undefined>(undefined)
  useLayoutEffect(()=>{
    if (!root.current || last.current===body) return
    const lines=body.split('\n')
    const nodes=lines.map((line,i)=>{
      const url=line.match(marketPicture)?.[1]
      if(url){const img=document.createElement('img');img.src=url;img.alt='作品配图';return img}
      const node=document.createElement(hints[line]?'h3':'p')
      if(line) node.textContent=line
      else {node.append(document.createElement('br'));node.dataset.hint=hints[lines[i-1]]||''}
      return node
    })
    root.current.replaceChildren(...nodes);last.current=body
  },[body])
  return <div ref={root} className="market-writing" role="textbox" aria-label="图文正文" aria-multiline contentEditable={!disabled} suppressContentEditableWarning
    onInput={()=>{const value=Array.from(root.current!.childNodes,serialize).join('').trimEnd();last.current=value;onChange(value)}}
    onDragOver={e=>e.preventDefault()} onDrop={e=>{e.preventDefault();if(!disabled)upload(Array.from(e.dataTransfer.files))}}
    onPaste={e=>{e.preventDefault();if(disabled)return;if(e.clipboardData.files.length)upload(Array.from(e.clipboardData.files));else document.execCommand('insertText',false,e.clipboardData.getData('text/plain'))}}/>
}

