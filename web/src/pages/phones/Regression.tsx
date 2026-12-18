import { App, Button, Modal, Select, Alert, Space, Tag, Popover } from 'antd'
import { useState,useEffect } from 'react'
import { api, LOCAL } from '@/data/api'
import type { Run } from '@/data/r6'
import type { Phone,Host } from '@/data/types'

const labels:Record<string,string>={running:'执行中',idle:'待命',passed:'通过',failed:'未通过',interrupted:'已中断',ok:'正常',notice:'提醒',checking:'检查中',error:'异常'}
export function Health({phone:p}:{phone:Phone}){
 const { message }=App.useApp()
 const h=p.storeHealth
 const [busy,set]=useState(false)
 if(!p.gapps||![15,16].includes(p.androidVersion)||p.status!=='running')return null
 const state=p.settings?.state==='failed'?'error':h?.state??'checking'
 const refresh=async()=>{set(true);try{await api.healthCheck(p.id);message.success('已安排重新检查')}catch(e){message.error(String(e))}finally{set(false)}}
 return <Popover trigger="click" title="商店版设备健康" content={<div style={{maxWidth:340}}>
 {h&&<>
 <div>{new Date(h.checkedAt*1000).toLocaleTimeString()} · 本轮第 {h.samples} 次</div>
 <div>核心进程变化 {h.restarts} 次 · 崩溃事件 {h.crashes} · ANR {h.anr}</div>
 <div>崩溃日志命中 {h.fatal} 条 · 统计最近日志窗口</div>
 <div>GPU {h.gpu} · {h.audio} · {h.media}</div>
 {h.issues?.map((x,i)=><div key={i} style={{color:'#df5144'}}>{x}</div>)}
 {h.notes?.map(x=><div key={x}>{x}</div>)}
 {p.hardwareCheck?.defaults?.map(x=><div key={x}>{x}</div>)}
 </>}
 {p.settings?.state==='failed'&&<div>设备设置失败</div>}
 <Button size="small" loading={busy} onClick={refresh}>重新检查</Button>
 </div>}><Tag style={{cursor:'pointer'}} color={state==='error'?'red':state==='notice'?'orange':state==='ok'?'green':'blue'}>{labels[state]}</Tag></Popover>
}
export function Regression({hosts}:{hosts:Host[]}){
 const options=hosts.filter(h=>h.online&&h.gappsVersions?.includes(15)&&h.gappsVersions?.includes(16)).map(h=>({label:h.name,value:h.serverId??LOCAL}))
 const [open,show]=useState(false), [mode,setMode]=useState('standard'),[sid,setSid]=useState<string>(),[run,setRun]=useState<Run>(),[busy,setBusy]=useState(false)
 const {message}=App.useApp()
 const target=sid??options[0]?.value
 useEffect(()=>{
  if(!open||!target)return
  let done=false,t:number|undefined
  const poll=async()=>{try{const r=await api.regression(undefined,target);if(!done)setRun(r)}catch(e){if(!done)setRun({state:'failed',phase:String(e)})}finally{if(!done)t=window.setTimeout(poll,4500)}}
  void poll();return()=>{done=true;clearTimeout(t)}
 },[target,open])
 if(!options.length)return null
 async function start(){setBusy(true);try{setRun(await api.regression(mode,target))}catch(e){message.error(String(e))}finally{setBusy(false)}}
 const active=run?.state==='running'
 return <><Button onClick={()=>show(true)}>商店版验收</Button>
 <Modal width={670} open={open} title="Android 15 / 16 · 商店版验收" onCancel={()=>show(false)} footer={<Space>
 {run?.id&&<Button href={'data:application/json;charset=utf-8,'+encodeURIComponent(JSON.stringify(run,null,2))} download={'Q1-'+run.id+'.json'}>保存报告</Button>}
 <Button onClick={()=>show(false)}>关闭</Button>
 <Button type="primary" disabled={active||!target||!run} loading={busy} onClick={start}>开始验收</Button>
 </Space>}>
 <Space wrap><Select options={options} value={target} style={{minWidth:150}} disabled={busy} onChange={v=>{setSid(v);setRun(undefined)}}/>
 <Select value={mode} disabled={busy||active} onChange={setMode} options={[{label:'快速检查',value:'quick'},{label:'标准回归',value:'standard'},{label:'完整回归',value:'full'},{label:'并发启动对照',value:'startup'}]}/></Space>
 <p>{mode==='quick'?'复查运行中的商店版，不安装应用。':'只在其他云机停止后启动临时机，测试后自动清理。请保留两个可用网络节点。'+(mode==='startup'?'两轮同时启动、两版各自单开和错峰启动，记录启动阶段与板子负载。':mode==='full'?'增加最新导入、无 NFC 或多镜头等代表档案。':'两版各选一个代表档案。')}关闭页面不影响任务。</p>
 {run&&<><Alert showIcon type={run.state==='passed'?'success':run.state==='failed'||run.state==='interrupted'?'error':'info'} title={(labels[run.state]??run.state)+' · '+run.phase} description={run.errors?.join('、')}/>
 <p>{run.version} {run.started} {run.end&&'至 '+run.end} {run.id&&' · '+run.id}</p>
 {run.previous&&<p>上次任务 {run.previous.id} · {labels[run.previous.state]}</p>}
 {run.warnings?.map(x=><p key={x}>{x}</p>)}
 <div style={{maxHeight:'42vh',overflow:'auto'}}>{run.rows?.map((r,i)=><details key={i} open={!!r.errors.length} style={{padding:'9px 0',borderTop:'1px solid #8883'}}>
 <summary style={{cursor:'pointer'}}>Android {r.os} · {r.model} {r.scenario} · {r.checks.filter(c=>c[3]).length}/{r.checks.length} 项通过 {r.errors.length?' · 有异常':''}</summary>
 {r.boots.length>0&&<p>就绪用时 {r.boots.map(b=>b.seconds+' 秒').join(' / ')}</p>}
 {r.installation&&<details open={r.installation.state==='failed'} style={{overflowWrap:'anywhere'}}>
 <summary>验收应用 · {r.installation.state==='verified'?'已核对安装包':r.installation.state==='failed'?'安装未通过':'检查中'} · {r.installation.seconds} 秒 · {r.installation.attempts.length} 次尝试</summary>
 {r.installation.attempts.map(a=><div key={a.number}>第 {a.number} 次 · 会话 {a.sessionId??'未建立'} · {a.outcome??'未提交'} · {a.packageState??'待核对'}</div>)}
 {r.installation.snapshots.map((s,n)=><div key={n}>{s.at} · 会话 {s.session} · 焦点 {s.focus} · 验证 {s.verification.join(' / ')||'暂无记录'}</div>)}
 <div>{r.installation.file}</div>
 </details>}
 {r.diagnostics?.map((d,j)=><div key={j} style={{overflowWrap:'anywhere'}}>
 <div>启动 {j+1} · 事件采样 {d.samples} 次 · 故障 {d.events.length} · {d.file}</div>
 {d.events.map((e,k)=><details key={k}><summary>{e.kind} · {e.process||'进程未确认'} · {e.reason||'原因未确认'}</summary>
 {e.main?.map((line,n)=><div key={n}>{line}</div>)}</details>)}
 {d.missing?.map((x,k)=><div key={k}>{x}</div>)}</div>)}
 {r.errors.map((x,j)=><div key={j} style={{color:'#df5144'}}>{x}</div>)}
 {r.newErrors?.length?<p>新增 {r.newErrors.join('、')}</p>:null}
 {r.resolved?.length?<p>恢复 {r.resolved.join('、')}</p>:null}
 {r.warnings.map(x=><div key={x}>{x}</div>)}
 {r.checks.map(([k,v,w,ok],j)=><div key={j} style={{overflowWrap:'anywhere'}}>{ok?'✓':'×'} {k} · {JSON.stringify(v)}{ok?'':'，预期 '+JSON.stringify(w)}</div>)}
 </details>)}</div>
 {run.end&&run.mode!=='quick'&&<p>{run.clean?'临时机已清理':'清理未确认，请检查任务记录'}</p>}
 </>}
 </Modal></>
}
