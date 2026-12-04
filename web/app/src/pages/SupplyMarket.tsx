import './supply-market.css'
import { ImagePlus, GitFork, ClipboardList } from 'lucide-react'
import { MarketDocument } from './MarketDocument'
import { useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { createHttpClient, getApiErrorMessage } from '@/lib/api/http'
import { uploadAuthedImage } from '@/lib/api/upload'

type Kind = 'project' | 'talent'
type Listing = { participant_role?: string; refund_by?: number; id: number; revision: number; user_id: number; kind: Kind; status: string; title: string; body: string; contact: string; budget: number; reason: string; contractor: number }
const user = createHttpClient('user')
const adminClient = createHttpClient('admin')
const labels: Record<string,string> = { pending:'待审核', approved:'已上架', rejected:'已退回', assigned:'进行中', completed:'已结算', cancelled:'已撤销', delisted:'已下架', refund_pending:'等待对方确认退款', disputed:'等待后台裁定', refunded:'已退款' }
const unit = 1000000
const picture = /^!\[图片\]\(((?:https?:\/\/|\/uploads\/)[^\s)]+)\)$/
function blank(kind: Kind):Listing {
 return {id:0,revision:0,user_id:0,kind,status:'',title:'',body:kind==='project'?'项目需求\n\n交付与验收\n':'专业技能\n\n工作经历\n\n项目经历与作品\n',contact:'',budget:0,reason:'',contractor:0}
}
function Contents({body}:{body:string}) {
 return <div className="space-y-1 break-words">{body.split('\n').map((line,i)=>{
 const url=line.match(picture)?.[1]
 return url?<img key={i} className="max-h-80 rounded-xl object-contain" src={url} alt="作品配图" />:<p className="min-h-2 whitespace-pre-wrap" key={i}>{line}</p>
 })}</div>
}
export default function SupplyMarket({admin=false}:{admin?:boolean}){
 const [kind,setKind]=useState<Kind>('project')
 const [list,setList]=useState<Listing[]>([])
 const [mine,setMine]=useState<Listing[]>([])
 const [rev,refresh]=useState(0)
 const [draft,edit]=useState<Listing>()
 const [detail,select]=useState<Listing>()
 const [history,showHistory]=useState(false)
 const [repo,setRepo]=useState<string>()
 const [message,notify]=useState('')
 const [busy,setBusy]=useState(false)
 const [loaded,setLoaded]=useState(false)
 const [reason,setReason]=useState('')
 const [recipient,setRecipient]=useState('')
 const file=useRef<HTMLInputElement>(null)
 const [wallet,setWallet]=useState<{available?:number;frozen?:number}>({})
 useEffect(()=>{
 if(admin)return
 const ctrl=new AbortController();const opts={signal:ctrl.signal}
 user.get<{credits:number}>('/user/credits/transfer-balance',opts).then(v=>setWallet(w=>({...w,available:v.credits}))).catch(()=>{})
 user.get<{frozen_balance:number}>('/user/invite',opts).then(v=>setWallet(w=>({...w,frozen:v.frozen_balance}))).catch(()=>{})
 return ()=>ctrl.abort()
 },[admin,rev])
 const locked=mine.filter(x=>x.participant_role==='owner'&&x.kind==='project'&&['pending','approved','assigned','refund_pending','disputed'].includes(x.status)).reduce((sum,x)=>sum+x.budget,0)
 const points=(n:number|undefined)=>n===undefined?'—':(n/unit).toLocaleString('zh-CN',{maximumFractionDigits:6})
 useEffect(()=>{
 const ctrl=new AbortController();const opts={signal:ctrl.signal};setLoaded(false)
 Promise.all([admin?adminClient.get<Listing[]>('/admin/market',opts):user.get<Listing[]>('/user/market',opts),admin?Promise.resolve([]):user.get<Listing[]>('/user/market/mine',opts)]).then(([all,own])=>{if(!ctrl.signal.aborted){setList(all);setMine(own);setLoaded(true)}}).catch(err=>{if(!ctrl.signal.aborted)notify(getApiErrorMessage(err))})
 return ()=>ctrl.abort()
 },[admin,rev])
 const resume=mine.find(x=>x.kind==='talent')
 function open(row:Listing){edit({...row});showHistory(false);setRepo(undefined);notify('');setRecipient('');setReason('')}
 function field<K extends keyof Listing>(key:K,value:Listing[K]){edit(d=>d&&({...d,[key]:value}))}
 async function run(action:()=>Promise<void>){setBusy(true);notify('');try{await action()}catch(e){notify(getApiErrorMessage(e))}finally{setBusy(false)}}
 function change(action:string,row:Listing){void run(async()=>{
 await (admin?adminClient:user).post((admin?'/admin/market/':'/user/market/')+action,row)
 edit(undefined);select(undefined);notify(action==='save'?'已提交审核':'操作已完成');refresh(n=>n+1)
 })}
 async function images(files:File[]){if(!files.length||busy)return;await run(async()=>{
 const urls:string[]=[];for(const f of files){const {url}=await uploadAuthedImage('user',f,'reference');if(!url)throw Error('图片上传失败');urls.push('![图片]('+url+')')}
 edit(d=>{if(!d)return d;const pos=d.body.length;return {...d,body:d.body.slice(0,pos)+'\n'+urls.join('\n')+'\n'+d.body.slice(pos)}})
 })}
 function importRepo(){void run(async()=>{const m=repo?.trim().match(/^(?:https:\/\/github\.com\/)?([\w-]+)\/([\w.-]+?)\/?$/);if(!m)throw Error('请输入 GitHub 公开仓库地址')
 const res=await fetch('https://api.github.com/repos/'+m[1]+'/'+m[2].replace(/\.git$/,''),{credentials:'omit'});if(!res.ok)throw Error('读取公开仓库失败');const data=await res.json()
 edit(d=>d&&({...d,body:d.body+'\n'+[data.full_name,data.description,data.html_url].filter(Boolean).join('\n')+'\n'}));setRepo(undefined)
 })}
 const alert=message&&<p role="status" className="text-sm text-muted-foreground">{message}</p>
 const readOnly=draft&&['assigned','completed','disputed','refund_pending','refunded'].includes(draft.status)
 return <main className="supply-market"><header className="market-heading"><div><h1>{admin?'供需市场审核':'供需市场'}</h1><p>{admin?'审核项目需求、人才简历与项目争议。':kind==='project'?'发现开放需求，查看预算与交付要求。':'按技能寻找项目合作伙伴。'}</p></div>{!admin&&<Button disabled={!loaded} onClick={()=>open(kind==='talent'&&resume?resume:blank(kind))}>{kind==='project'?'＋ 发布项目':resume?'编辑简历':'申请入驻'}</Button>}</header>
 <div className="market-tabs">{(['project','talent'] as const).map(k=><button aria-pressed={kind===k} key={k} onClick={()=>setKind(k)}>{k==='project'?'项目市场':'人才市场'}</button>)}</div>
 {!draft&&!detail&&alert}
 <div className="market-layout"><section><h2>{admin?(kind==='project'?'项目审核':'人才入驻审核'):(kind==='project'?'开放项目':'入驻人才')}</h2>
 <div className="market-grid">{list.filter(x=>x.kind===kind).map(x=>{const cover=x.body.split('\n').map(line=>line.match(picture)?.[1]).find(Boolean)
 return <button key={x.id} className="market-tile" onClick={()=>{select(x);setReason('')}}>{cover&&<img alt="" loading="lazy" src={cover}/>}<div className="market-pad"><small>{admin?labels[x.status]:kind==='project'?'项目需求':'人才简历'}</small><strong>{x.title}</strong><p className="line-clamp-2">{x.body.split('\n').filter(s=>!picture.test(s)).join(' ')}</p><div className="market-bottom"><b>{kind==='project'?points(x.budget)+' 积分':x.contact?'已留联系方式':'代表作品'}</b><small>{admin?'管理':kind==='project'?'看详情':'查看简历'} ↗</small></div></div></button>})}</div>
 {loaded&&!list.some(x=>x.kind===kind)&&<div className="market-empty"><ClipboardList size={28}/><strong>{admin?'暂无待审核记录':'暂无已上架的'+(kind==='project'?'项目':'简历')}</strong></div>}</section>
 <aside><h2>{admin?'审核队列':'我的项目积分'}</h2>{(admin?[['待审项目',list.filter(x=>x.kind==='project'&&x.status==='pending').length],['人才申请',list.filter(x=>x.kind==='talent'&&x.status==='pending').length],['项目争议',list.filter(x=>x.status==='disputed').length]]:[['可用积分',points(wallet.available)],['项目已锁定',loaded?points(locked):'—'],['冻结收益',points(wallet.frozen)]]).map(([label,value])=><p key={label}><span>{label}</span><b>{value}</b></p>)}
 {!admin&&<><h3>项目结算</h3><small>提交审核时锁定预算，验收后全额转入接单人的冻结收益，可转为可用积分或申请提现。</small></>}</aside></div> <Dialog open={!!detail} onOpenChange={v=>{if(!v&&!busy)select(undefined)}}><DialogContent className="market-detail max-h-[88dvh] overflow-auto sm:max-w-[740px]">{detail&&<><DialogTitle>{detail.title}</DialogTitle><Contents body={detail.body}/>{detail.kind==='project'&&<p>预算 {detail.budget/unit} 积分 · 平台手续费 0</p>}{detail.contact&&<p>联系方式　{detail.contact}</p>}
 {admin&&detail.status==='approved'&&<Button variant="outline" disabled={busy} onClick={()=>{if(window.confirm(detail.kind==='project'?'确认下架项目并退回 '+points(detail.budget)+' 积分？':'确认下架这份人才简历？'))change('delist',detail)}}>下架</Button>}
 {admin&&detail.status==='disputed'&&<><p>{detail.reason}</p><Input aria-label="裁定理由" placeholder="裁定理由" value={reason} onChange={e=>setReason(e.target.value)}/>{([["rule-refund","退还项目主"],["rule-pay","结算给接单人"]] as const).map(([a,label])=><Button key={a} disabled={busy||!reason.trim()} onClick={()=>{if(window.confirm(label+" "+detail.budget/unit+" 积分？"))change(a,{...detail,reason})}}>{label}</Button>)}</>}{admin&&detail.status==='pending'&&<><Input placeholder="退回原因" value={reason} onChange={e=>setReason(e.target.value)}/><div className="flex gap-2"><Button disabled={busy} onClick={()=>change('review',{...detail,status:'approved'})}>通过审核</Button><Button variant="outline" disabled={busy||!reason.trim()} onClick={()=>change('review',{...detail,status:'rejected',reason})}>退回</Button></div></>}{alert}</>}</DialogContent></Dialog>
 <Dialog open={!!draft} onOpenChange={v=>{if(!v&&!busy)edit(undefined)}}><DialogContent className="market-sheet max-h-[94dvh] overflow-auto sm:max-w-[760px]">{draft&&<><DialogTitle>{kind==='project'?'发布项目':'个人简历'}</DialogTitle>
 {kind==='project'&&<div className="flex gap-2"><Button variant={!history?'default':'outline'} onClick={()=>showHistory(false)}>项目编辑</Button><Button variant={history?'default':'outline'} onClick={()=>showHistory(true)}>我的项目</Button></div>}
 {history?<div className="grid gap-2">{mine.filter(x=>x.kind==='project').map(x=><Button variant="outline" key={x.id} onClick={()=>open(x)}>{x.title} · {labels[x.status]}</Button>)}{!mine.some(x=>x.kind==='project')&&'暂无历史项目'}</div>:<>
 {draft.status&&<p>{labels[draft.status]}　{draft.reason}</p>}
 <fieldset disabled={busy||!!readOnly} className="grid gap-3"><label>{kind==='project'?'项目名称':'姓名'}<Input value={draft.title} maxLength={60} onChange={e=>field('title',e.target.value)}/></label>
 {kind==='project'&&<label>项目预算（可用通用积分）<Input type="number" min="0" step="0.000001" value={draft.budget/unit||''} onChange={e=>field('budget',Math.round(Number(e.target.value)*unit))}/></label>}
 <label>联系方式（选填，审核后公开）<Input placeholder="微信、QQ 或电子邮箱" value={draft.contact} maxLength={80} onChange={e=>field('contact',e.target.value)}/></label>
 <MarketDocument key={draft.id} body={draft.body} disabled={busy||!!readOnly} onChange={v=>field('body',v)} upload={files=>void images(files)}/> <div className="market-tools"><input type="file" accept="image/*" multiple hidden ref={file} onChange={e=>{void images(Array.from(e.target.files||[]));e.target.value=''}}/><Button variant="outline" onClick={()=>file.current?.click()}><ImagePlus size={17}/>插入图片</Button>{kind==='talent'&&<Button variant="outline" onClick={()=>setRepo(repo===undefined?'':undefined)}><GitFork size={17}/>GitHub 导入</Button>}</div>
 {repo!==undefined&&<div className="flex gap-2"><Input value={repo} placeholder="github.com/作者/仓库" onChange={e=>setRepo(e.target.value)}/><Button onClick={importRepo}>导入作品</Button></div>}</fieldset>
 {kind==='project'&&<p className="text-sm text-muted-foreground">提交时锁定预算，验收后全额转入接单人的冻结收益。平台手续费为 0。</p>}
 {!readOnly&&<Button disabled={busy||!draft.title.trim()||!draft.body.trim()||draft.body.trim()===blank(kind).body.trim()||(kind==='project'&&!draft.budget)} onClick={()=>change('save',draft)}>提交审核</Button>}
 {kind==='project'&&['pending','approved'].includes(draft.status)&&<Button variant="outline" disabled={busy} onClick={()=>change('cancel',draft)}>撤销并解锁预算</Button>}
 {kind==='project'&&draft.status==='approved'&&<div className="flex gap-2"><select aria-label="接单人才" value={recipient} onChange={e=>setRecipient(e.target.value)}><option value="">选择接单人才</option>{list.filter(x=>x.kind==='talent'&&x.user_id!==draft.user_id).map(x=><option key={x.id} value={x.user_id}>{x.title}</option>)}</select><Button disabled={busy||!recipient} onClick={()=>change('assign',{...draft,contractor:Number(recipient)})}>指定接单人</Button></div>}
 {['assigned','refund_pending'].includes(draft.status)&&<><Input placeholder="退款或争议说明" value={reason} onChange={e=>setReason(e.target.value)}/><div className="flex flex-wrap gap-2">{draft.status==='assigned'&&<Button variant="outline" disabled={busy||!reason.trim()} onClick={()=>change('request-refund',{...draft,reason})}>申请全额退款</Button>}{draft.status==='refund_pending'&&draft.refund_by!==(draft.participant_role==='owner'?draft.user_id:draft.contractor)&&<Button disabled={busy} onClick={()=>{if(window.confirm('确认将项目款全额退还项目主？'))change('agree-refund',draft)}}>同意退款</Button>}<Button variant="outline" disabled={busy||!reason.trim()} onClick={()=>change('dispute',{...draft,reason})}>申请后台裁定</Button></div></>}
 {draft.status==='assigned'&&draft.participant_role==='owner'&&<Button disabled={busy} onClick={()=>{if(window.confirm('确认验收并全额结算 '+draft.budget/unit+' 积分？'))change('complete',draft)}}>验收并结算</Button>}</>}{alert}</>}</DialogContent></Dialog></main>
}
