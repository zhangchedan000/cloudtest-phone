import { CaretRightOutlined, DeleteOutlined, EditOutlined, EyeOutlined, PauseOutlined, PlusOutlined, TeamOutlined } from '@ant-design/icons'
import { App, Button, ColorPicker, Empty, Input, Select, Space, Tooltip } from 'antd'
import { useState } from 'react'
import { PageHeader } from '@/components/bits'
import { onServer, ServerSelect } from '@/components/ServerSelect'
import { LOCAL } from '@/data/api'
import { useWorkspace } from '@/data/store'
import type { Group, Phone } from '@/data/types'

/**
 * 分组页（2026-12-11 用户要求：左侧加「分组」入口；云机页那个「分组管理」小窗口只能改名改色，没什么用）。
 * 每个分组一张卡：几台 / 运行中、组里的手机（点 × 移出）、往组里加手机、整组开机 / 关机、去云机页只看这组、改名改色、删除。
 * 最后一张是「未分组」，方便把手机分进去。分组是每台服务器各一份，多台服务器时上面切换。
 */
const STATUS_TXT: Record<string, string> = { running: '运行中', starting: '开机中', stopped: '关机', suspended: '待机', hibernated: '休眠', error: '出错' }

export function GroupsPage() {
  const ws = useWorkspace()
  const { message, modal } = App.useApp()
  const [sid, setSid] = useState(LOCAL)
  const [name, setName] = useState('')
  const groups = onServer(ws.groups, sid)
  const phones = onServer(ws.phones, sid)
  const inGroup = (gid: string) => phones.filter((p) => (p.groupId ?? '') === gid)
  const ungrouped = phones.filter((p) => !p.groupId || !groups.some((g) => g.id === p.groupId))

  const add = async () => {
    const n = name.trim()
    if (!n) { message.info('先填个分组名'); return }
    if (groups.some((g) => g.name === n)) { message.warning('已经有叫这个的分组了'); return }
    await ws.saveGroup({ name: n, color: '#2f6bff', serverId: sid })
    setName('')
  }
  // 去云机页只看这一组：写好云机页的分组筛选，再切页面
  const viewOnPhones = (g: Group) => {
    try { localStorage.setItem('pp.phones.group', JSON.stringify(`${g.serverId ?? LOCAL}|${g.id}`)) } catch { /* 记不住就只切页面 */ }
    location.hash = 'phones'
  }
  const remove = (g: Group) => {
    const n = inGroup(g.id).length
    modal.confirm({
      title: `删除分组「${g.name}」？`, content: n ? `组里的 ${n} 台手机会变成未分组，手机本身不受影响。` : '这个分组是空的。',
      okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
      onOk: () => ws.removeGroup(g.id, sid)
    })
  }

  const card = (g: Group | undefined, list: Phone[]) => {
    const running = list.filter((p) => p.status === 'running').length
    const others = phones.filter((p) => !list.includes(p))
    return (
      <section key={g?.id ?? '__none'} className={`pp-gcard ${g ? '' : 'pp-gcard-none'}`}>
        <div className="pp-gcard-head">
          {g ? <ColorPicker size="small" value={g.color} onChangeComplete={(c) => void ws.saveGroup({ ...g, color: c.toHexString() })} />
            : <span className="pp-gcard-dot" />}
          {g ? <Input className="pp-gcard-name" variant="borderless" defaultValue={g.name} key={g.name} maxLength={30} title="点这里改分组名"
            suffix={<EditOutlined className="pp-gcard-edit" onMouseDown={(e) => { e.preventDefault(); (e.currentTarget.closest('.ant-input-affix-wrapper')?.querySelector('input') as HTMLInputElement | null)?.focus() }} />}
            onBlur={(e) => { const v = e.target.value.trim(); if (!v) { message.warning('分组名不能空'); e.target.value = g.name } else if (v !== g.name) void ws.saveGroup({ ...g, name: v }) }}
            onPressEnter={(e) => (e.target as HTMLInputElement).blur()} />
            : <b className="pp-gcard-name">未分组</b>}
          <span className="pp-gcard-count"><b>{list.length}</b> 台{list.length > 0 && <>，<b className={running ? 'ok' : ''}>{running}</b> 台运行中</>}</span>
          <span className="pp-gcard-gap" />
          {g && <Tooltip title="去云机页只看这一组"><Button size="small" type="text" icon={<EyeOutlined />} onClick={() => viewOnPhones(g)} /></Tooltip>}
          {g && <Tooltip title="删除分组（手机不删）"><Button size="small" type="text" danger icon={<DeleteOutlined />} onClick={() => remove(g)} /></Tooltip>}
        </div>

        <div className="pp-gcard-phones">
          {list.length === 0 ? <span className="pp-muted pp-small">{g ? '还没有手机，下面加' : '所有手机都分好组了'}</span>
            : list.map((p) => (
              <span key={p.id} className={`pp-gchip st-${p.status}`} title={`${p.name} · ${STATUS_TXT[p.status] ?? p.status}`}>
                <i />{p.name}
                {g && <button type="button" aria-label={`把 ${p.name} 移出分组`} onClick={() => void ws.assign([p.id], { groupId: '' })}>×</button>}
              </span>
            ))}
        </div>

        <div className="pp-gcard-foot">
          {g ? (
            <Select<string[]> mode="multiple" size="small" value={[]} placeholder={others.length ? '把手机加进这组…' : '没有别的手机了'} disabled={!others.length}
              style={{ flex: 1, minWidth: 180 }} optionFilterProp="label" showSearch
              options={others.map((p) => ({ value: p.id, label: p.groupId ? `${p.name}（现在在「${ws.groupOf(p)?.name ?? '?'}」）` : p.name }))}
              onChange={(ids) => { if (ids.length) void ws.assign(ids, { groupId: g.id }) }} />
          ) : <span className="pp-muted pp-small" style={{ flex: 1 }}>在上面分组的「把手机加进这组」里选，就能分进去</span>}
          {list.length > 0 && (
            <Space size={4}>
              <Button size="small" icon={<CaretRightOutlined />} disabled={list.every((p) => p.status === 'running' || p.status === 'starting')}
                onClick={() => void ws.setStatus(list.filter((p) => p.status !== 'running' && p.status !== 'starting').map((p) => p.id), 'running')}>全部开机</Button>
              <Button size="small" icon={<PauseOutlined />} disabled={!running}
                onClick={() => modal.confirm({
                  title: `关掉「${g?.name ?? '未分组'}」里运行中的 ${running} 台？`, okText: '关机', cancelText: '取消',
                  onOk: () => ws.setStatus(list.filter((p) => p.status === 'running').map((p) => p.id), 'stopped')
                })}>全部关机</Button>
            </Space>
          )}
        </div>
      </section>
    )
  }

  return (
    <div className="pp-page pp-groups">
      <PageHeader title="分组" sub={`共 ${groups.length} 个分组，${phones.length - ungrouped.length} 台已分组，${ungrouped.length} 台未分组`}
        actions={<ServerSelect value={sid} onChange={setSid} />} />
      <div className="pp-groups-new">
        <Space.Compact style={{ width: 360, maxWidth: '100%' }}>
          <Input prefix={<TeamOutlined />} value={name} maxLength={30} placeholder="新分组名，比如：测试组 A" onChange={(e) => setName(e.target.value)} onPressEnter={() => void add()} />
          <Button type="primary" icon={<PlusOutlined />} onClick={() => void add()}>新建分组</Button>
        </Space.Compact>
      </div>
      {groups.length === 0 && phones.length === 0
        ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有手机和分组" />
        : <div className="pp-groups-grid">
          {groups.map((g) => card(g, inGroup(g.id)))}
          {card(undefined, ungrouped)}
        </div>}
    </div>
  )
}
