import { App, Button, Modal, Select, Alert, Space, Tag, Popover } from 'antd'
import { useState,useEffect } from 'react'
import { api, LOCAL } from '@/data/api'
import type { Run, SystemGraphics } from '@/data/r6'
import type { Phone,Host } from '@/data/types'

function GraphicsStats({stats}:{stats?:SystemGraphics}){
 if(!stats)return null
 const value=(x?:boolean)=>x==null?'未知':x?'有记录':'无记录'
 return <div>系统包级统计 · GLES 上下文 {value(stats.createdGlesContext)} · Vulkan 设备 {value(stats.createdVulkanDevice)} · Zygote 直接子进程 {stats.zygoteParent==null?'未知':stats.zygoteParent?'是':'否'}</div>
}
const labels:Record<string,string>={running:'执行中',idle:'待命',passed:'通过',failed:'未通过',interrupted:'已中断',ok:'正常',notice:'提醒',checking:'检查中',error:'异常'}
export function Health({phone:p}:{phone:Phone}){
 const { message }=App.useApp()
 const h=p.storeHealth
 const hw=p.hardwareCheck
 const names:Record<string,string>={refreshRate:'刷新率',touchPoints:'触控点',storageTotal:'存储',androidVersion:'安卓',timezone:'时区'}
 const [busy,set]=useState(false)
 if(!p.gapps||![15,16].includes(p.androidVersion)||p.status!=='running')return null
 const state=p.settings?.state==='failed'?'error':h?.state??'checking'
 const refresh=async()=>{set(true);try{await api.healthCheck(p.id);message.success('已安排重新检查')}catch(e){message.error(String(e))}finally{set(false)}}
 return <Popover trigger="click" title="商店版设备健康" content={<div style={{maxWidth:390,maxHeight:"65vh",overflowY:"auto"}}>
 {h&&<>
 <div>{new Date(h.checkedAt*1000).toLocaleTimeString()} · 本轮第 {h.samples} 次</div>
 <div>核心进程变化 {h.restarts} 次 · 崩溃事件 {h.crashes} · ANR {h.anr}</div>
 <div>崩溃日志命中 {h.fatal} 条 · 统计最近日志窗口</div>
 <div>GPU {h.gpu} · {h.audio} · {h.media}</div>
 {h.issues?.map((x,i)=><div key={i} style={{color:'#df5144'}}>{x}</div>)}
 {h.notes?.map(x=><div key={x}>{x}</div>)}
 {(h.googleUpdates===1||(h.googleReloads??0)>0)&&<div>Google {h.googleUpdates===1?((h.googleReloads??0)>0?'软件包更新和模块重载':'软件包更新'):'模块重载'}后已恢复，服务与桌面复核通过</div>}
 <div>启动进程变化 {p.gmsInit?.startupChanges??'待查'} · Google 退出记录（含模块重载） {h.googleRestarts??'待查'} · 桌面冻结日志 {h.homeFreezes??'待查'}</div>
 <div>节点登记 {h.nodeRegion||'未知'} / {h.nodeZone||'未知'} · 系统 {hw?.readings?.zone||'待查'}</div>
 <div>电池 {hw?.designMah??'待查'} mAh · {hw?.designSource||'来源待查'}</div>
 {p.resolved?.filter(x=>Object.prototype.hasOwnProperty.call(names,x.key)).map(x=><div key={x.key}>
 {names[x.key]}配置 {String(x.value??'未填')} · {x.reason||'待采样'}{!x.applied?'（待核对）':''}</div>)}
 {hw?.defaults?.map((x,i)=><div key={i}>{x}</div>)}
 </>}
 {p.settings?.state==='failed'&&<div>设备设置失败</div>}
 <Button size="small" loading={busy} onClick={refresh}>重新检查</Button>
 </div>}><Tag style={{cursor:'pointer'}} color={state==='error'?'red':state==='notice'?'orange':state==='ok'?'green':'blue'}>{labels[state]}</Tag></Popover>
}
export function Regression({hosts}:{hosts:Host[]}){
 const options=hosts.filter(h=>h.online&&h.gappsVersions?.some(v=>v===15||v===16)).map(h=>({label:h.name,value:h.serverId??LOCAL,pair:h.gappsVersions?.includes(15)&&h.gappsVersions?.includes(16)}))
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
 const needPair=mode!=='quick'&&!options.find(x=>x.value===target)?.pair
 const active=run?.state==='running'
 return <><Button onClick={()=>show(true)}>商店版验收</Button>
 <Modal width={670} open={open} title="Android 15 / 16 · 商店版验收" onCancel={()=>show(false)} footer={<Space>
 {run?.id&&<Button href={'data:application/json;charset=utf-8,'+encodeURIComponent(JSON.stringify(run,null,2))} download={'Q1-'+run.id+'.json'}>保存报告</Button>}
 <Button onClick={()=>show(false)}>关闭</Button>
 <Button type="primary" disabled={active||!target||!run||needPair} loading={busy} onClick={start}>开始验收</Button>
 </Space>}>
 <Space wrap><Select options={options} value={target} style={{minWidth:150}} disabled={busy} onChange={v=>{setSid(v);setRun(undefined)}}/>
 <Select value={mode} disabled={busy||active} onChange={setMode} options={[{label:'快速检查',value:'quick'},{label:'标准回归',value:'standard'},{label:'完整回归',value:'full'},{label:'并发启动对照',value:'startup'},{label:'六机并发',value:'six'},{label:'最新机型验收',value:'newest'}]}/></Space>
 <p>{needPair?'单版本板仅支持快速检查。':mode==='six'?'两版各三台同时请求，Q1 首次启动分批错峰，需六个空闲网络节点、16 GiB 可用内存和 32 GiB 剩余空间，仅在其他实例停止时运行。':mode==='newest'?'各版本选最近更新的兼容档案，使用两个临时机检查应用、设备及本地 Chrome 页面。':mode==='quick'?'复查运行中的商店版，不安装应用。':'只在其他云机停止后启动临时机，测试后自动清理。请保留两个可用网络节点。'+(mode==='startup'?'两轮同时启动、两版各自单开及双向错峰启动，记录启动阶段与板子负载。':mode==='full'?'增加代表档案并分别校验独立程序、普通 APK、验收 APK 和 Chrome（WebGL 1、2 及 PNG 导出）。':'两版各选一个代表档案，分别验证独立程序、普通 APK 和验收 APK。')}关闭页面不影响任务。</p>
 {run&&<><Alert showIcon type={run.state==='passed'?'success':run.state==='failed'||run.state==='interrupted'?'error':'info'} title={(labels[run.state]??run.state)+' · '+run.phase} description={run.errors?.join('、')}/>
 <p>{run.historical?'历史报告 · ':''}{run.version} {run.started} {run.end&&'至 '+run.end} {run.id&&' · '+run.id}</p>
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
 {r.profileSource&&<div>{r.profileSource==='builtin'?'内置':'本地导入'} · {r.crossVersion?'跨版本运行':'同版本运行'}</div>}
 {([['独立程序',r.standaloneGraphics],['普通 APK',r.plainGraphics],['普通 APK 重建上下文',r.recreatedGraphics],['验收 APK',r.nativeGraphics]] as const).map(([label,g])=>g&&<div key={label}>
 <div>{label} · {g.version||'GLES'} · {g.state==='passed'?'通过':g.reason||'未通过'}{g.elapsedMs!=null&&' · '+g.elapsedMs+' ms'}</div>
 <div>标准图差异 {g.different??'待查'} / {g.pixels??'待查'} 像素 · 重绘差异 {g.changed??'待查'} 通道 · 单像素对照 {g.control??'待查'} / 1</div>
 <GraphicsStats stats={g.system}/>
 {g.stable!=null&&<div>上下文重建前后指标{g.stable?'一致':'不同'}</div>}
 {g.driverGrid?.state==='not-applicable'&&<div>板载 GPU 已核实 · 转接库校准不适用 · 重绘与恢复正常</div>}
 {g.driverGrid&&g.driverGrid.state!=='not-applicable'&&<div>转接库校准 {g.driverGrid.state==='passed'?'通过':g.driverGrid.state==='unavailable'?'未验证':'未通过'} · 实测 {g.driverGrid.detected??'待查'} / 256 · 位置或强度不符 {g.driverGrid.unexpected??'待查'} · 重复差异 {g.driverGrid.repeat??'待查'} · 关闭后残留 {g.driverGrid.residual??'待查'}</div>}
 <div>档案 {g.declared||'未记录'} · {label} {g.renderer||'待查'}{g.systemRenderer&&' · 系统合成器 '+g.systemRenderer}</div>
 <div>纹理边长上限 · 档案 {g.declaredMaxTexture??'未记录'} · 实测 {g.maxTexture??'待查'}</div>
 </div>)}
 {r.browser&&<div>Chrome {r.browser.state==='passed'?'通过':r.browser.reason||'检查中'} · 等待入口 {r.browser.readySeconds??'待查'} 秒 · {r.browser.screenshot}
 <GraphicsStats stats={r.browser.system}/>
 {r.browser.gpuWatch&&<div>GPU 日志覆盖 {r.browser.gpuWatch.samples.filter(s=>s.covered).length} / {r.browser.gpuWatch.samples.length} · Chrome 图形事件 {r.browser.gpuWatch.events.length} 条 · 未归属 {r.browser.gpuWatch.unattributed?.length??0} 条</div>}
 {r.browser.presentation&&<div>WebGL 上下文组合通过 {r.browser.presentation.filter(s=>s.ok).length} / 16</div>}
 {r.browser.contexts?Object.entries(r.browser.contexts).map(([name,g])=><div key={name}>
 {name==='webgl2'?'WebGL 2':'WebGL 1'} 回读 {g.readState==='passed'?'通过':'未通过'} · 标准图差异 {g.readback.different??'待查'} 像素 · 重绘差异 {g.readback.changed??'待查'} 通道 · 单像素对照 {g.readback.control??'待查'} / 1 · 纹理上限 {g.readback.maxTexture??'待查'} · PNG {g.pngState==='passed'?'通过':'未通过'} · {g.png.frames??0} 帧 · 差异 {g.png.mismatches??'待查'} 通道
 {g.context&&<div>网页接口报告 · {g.context.version||'版本未知'} · {g.context.details||g.context.renderer||'渲染器未知'}</div>}
 {g.pageGrid&&<div>本地页面绘制对照 {g.pageGrid.state==='passed'?'通过':'未通过'} · 实测 {g.pageGrid.detected??'待查'} / 256 · 重复差异 {g.pageGrid.repeat??'待查'} · 关闭后残留 {g.pageGrid.residual??'待查'} · 浏览器底层调用未确认</div>}
 </div>):r.browser.webGL&&<div>WebGL 像素 {r.browser.webGL.pixels} · 误差超限通道 {r.browser.webGL.errors} · 重绘差异 {r.browser.webGL.changed}</div>}
 </div>}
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
