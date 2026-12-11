import { CloudServerOutlined, DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons'
import { Alert, App, Button, Input, Modal, Progress, Space, Switch, Tabs, Tag } from 'antd'
import { PageHeader, StatusTag } from '@/components/bits'
import { useState } from 'react'
import { usePersisted } from '@/data/persist'
import { api, LOCAL } from '@/data/api'
import { useWorkspace } from '@/data/store'
import { AddServerModal } from './AddServerModal'
import { TrashCard } from './TrashCard'
import { BackupsCard } from './BackupsCard'

/**
 * 机器：每台机器上跑一个管家程序，一个页面管所有机器（2026-11-15 加多台服务器）。
 * 打开管理页的这台是「本机」；别的服务器在这里添加（地址 + 口令），添加后它的手机、代理、分组都会出现在页面上。
 */
export function HostsPage() {
  const ws = useWorkspace()
  const { message } = App.useApp()
  const [adding, setAdding] = useState(false)
  const [tab, setTab] = usePersisted('pp.hosts.tab', 'hosts')
  const live = ws.mode === 'live'

  // 改名：本机（LOCAL）存到那台管家自己身上（PUT /api/host），别的服务器改这个页面里的显示名。
  const rename = (sid: string, old: string, remote: boolean) => {
    let name = old
    Modal.confirm({
      title: '机器改名',
      content: <Input defaultValue={old} maxLength={40} onChange={(e) => { name = e.target.value }} />,
      onOk: async () => {
        const n = name.trim()
        if (!n) return
        if (remote) await api.updateServer(sid, { name: n })
        else await api.renameHost(n, sid)
        await ws.refresh()
      }
    })
  }
  const remove = (sid: string, name: string) => Modal.confirm({
    title: `从列表里去掉「${name}」？`,
    content: '只是这个页面不再显示它，那台服务器上的云手机照常运行、数据不动，以后可以再添加回来。',
    okButtonProps: { danger: true },
    onOk: async () => { try { await api.deleteServer(sid); await ws.refresh() } catch (e) { message.error(`去掉失败：${(e as Error).message}`) } }
  })

  return (
    <div className="pp-page">
      <PageHeader title="主机" sub="一台机器上跑一个管家程序。添加别的机器后，它的手机、代理、分组都会出现在这里，画面和操作直接连那台。"
        actions={<Button type="primary" icon={<PlusOutlined />} disabled={!live} onClick={() => setAdding(true)}>添加设备</Button>} />
      <Tabs activeKey={tab} onChange={setTab} items={[
        { key: 'hosts', label: `机器 ${ws.hosts.length}` },
        { key: 'backups', label: '备份' },
        { key: 'trash', label: '回收站' }
      ]} />
      {tab === 'hosts' && <div className="pp-grid pp-grid-wide">
        {ws.hosts.map((h) => {
          const phones = ws.phones.filter((p) => p.hostId === h.id)
          const running = phones.filter((p) => p.status === 'running').length
          const sid = h.serverId ?? LOCAL
          const remote = sid !== LOCAL
          const memPct = Math.round((h.memUsedGb / h.memGb) * 100)
          const diskPct = Math.round((h.diskUsedGb / h.diskGb) * 100)
          return (
            <section key={h.id} className={`pp-hcard ${h.online ? '' : 'pp-hcard-off'}`}>
              <header className="pp-hcard-head">
                <div className="pp-hcard-ico"><CloudServerOutlined /></div>
                <div className="pp-hcard-title">
                  <b title={h.name}>{h.name}{!remote && ws.servers.length > 0 && <Tag className="pp-hcard-tag">本机</Tag>}</b>
                  <span>{remote ? h.url : h.location}</span>
                </div>
                {h.online ? <StatusTag tone="ok" text="在线" /> : <StatusTag tone="bad" text="连不上" />}
                <Space size={0} className="pp-hcard-tools">
                  <Button size="small" type="text" icon={<EditOutlined />} title="改名" disabled={!live || (!remote && !h.online)} onClick={() => rename(sid, h.name, remote)} />
                  {remote && <Button size="small" type="text" danger icon={<DeleteOutlined />} title="从列表去掉" onClick={() => remove(sid, h.name)} />}
                </Space>
              </header>
              {!h.online && <Alert type="error" showIcon className="pp-alert" title="连不上这台服务器" description={`${h.url ?? ''}：${h.error ?? ''}。检查地址、口令（服务器上 /etc/prism-phone/agent.env 的 PP_TOKEN），以及那台的管家程序在不在运行。`} />}
              {h.online && h.gpuFamily === 'software' && <div className="pp-host-note">开发机：没有显卡（软件渲染），只用于开发测试，不要登录真实账号。</div>}
              {h.online && <>
                <div className="pp-hcard-nums">
                  <div><b>{phones.length}</b><span>台云手机</span></div>
                  <div><b className="pp-hcard-run">{running}</b><span>运行中</span></div>
                  <div><b>{h.maxRunning}</b><span>同时最多</span></div>
                </div>
                <div className="pp-hcard-meters">
                  <div className="pp-hmeter"><div className="pp-hmeter-top"><span>内存</span><span>{h.memUsedGb} / {h.memGb} GB</span></div><Progress percent={memPct} showInfo={false} size="small" status={memPct >= 90 ? 'exception' : 'normal'} /></div>
                  <div className="pp-hmeter"><div className="pp-hmeter-top"><span>硬盘</span><span>{h.diskUsedGb} / {h.diskGb} GB</span></div><Progress percent={diskPct} showInfo={false} size="small" status={diskPct >= 90 ? 'exception' : 'normal'} /></div>
                </div>
                <dl className="pp-hcard-specs">
                  {remote && <><dt>位置</dt><dd>{h.location}</dd></>}
                  <dt>显卡</dt><dd>{h.gpu}</dd>
                  <dt>架构 / 内核</dt><dd>{h.arch} · {h.kernel}</dd>
                  {h.oled && <><dt>正面小屏</dt><dd><OledSwitch sid={sid} on={h.oledOn ?? false} /></dd></>}
                </dl>
              </>}
            </section>
          )
        })}
      </div>}
      {tab === 'backups' && ws.hosts.filter((h) => h.online).map((h) => <BackupsCard key={h.id} serverId={h.serverId ?? LOCAL} title={ws.hosts.length > 1 ? h.name : undefined} />)}
      {tab === 'trash' && ws.hosts.filter((h) => h.online).map((h) => <TrashCard key={h.id} serverId={h.serverId ?? LOCAL} title={ws.hosts.length > 1 ? h.name : undefined} />)}

      <AddServerModal open={adding} onClose={() => setAdding(false)} />
    </div>
  )
}

/** 正面小屏开关：点一下开/关这台机器正面的小屏。熄屏后机器照常跑，只是屏不亮（晚上想关就关）。 */
function OledSwitch({ sid, on }: { sid: string; on: boolean }) {
  const { message } = App.useApp()
  const [checked, setChecked] = useState(on)
  const [busy, setBusy] = useState(false)
  const toggle = async (next: boolean) => {
    setBusy(true)
    try {
      await api.setOled(next, sid)
      setChecked(next)
      message.success(next ? '小屏已点亮' : '小屏已熄灭')
    } catch (error) {
      message.error((error as Error).message)
    } finally {
      setBusy(false)
    }
  }
  return <Switch checked={checked} loading={busy} onChange={(v) => void toggle(v)} checkedChildren="亮" unCheckedChildren="灭" />
}
