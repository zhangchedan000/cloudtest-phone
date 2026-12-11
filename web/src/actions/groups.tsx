import { PlusOutlined, TeamOutlined } from '@ant-design/icons'
import { App, Button, Input, Space, type InputRef } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { onServer } from '@/components/ServerSelect'
import { useWorkspace } from '@/data/store'
import type { Group } from '@/data/types'

/**
 * 分组操作：全软件只有这一份（2026-12-12 用户：「功能在底层做一份，哪个页面要用就把按钮接过来，别每个页面各写一套」）。
 * 分组页、多控页的「分组管理」小窗口都用这里——以前各写一套，小窗口漏了「名字空着要提示」，点新建像没反应。
 * 新建 / 改名 / 改颜色 / 删除的检查和提示都在这里改，改一处所有页面一起变。
 */

/** 下一个预填的分组名：「分组 1」「分组 2」…往后排，跳过已经用掉的（用户 12-12：像钥匙那样预填，能自己改）。 */
export function nextGroupName(groups: Pick<Group, 'name'>[]): string {
  const used = new Set(groups.map((g) => g.name.trim()))
  let n = 1
  for (const g of groups) {
    const m = /^分组\s*(\d+)$/.exec(g.name.trim())
    if (m) n = Math.max(n, Number(m[1]) + 1)
  }
  while (used.has(`分组 ${n}`)) n++
  return `分组 ${n}`
}

export function useGroupActions() {
  const ws = useWorkspace()
  const { message, modal } = App.useApp()
  const sameServer = (sid: string) => onServer(ws.groups, sid)
  const phonesIn = (g: Group) => onServer(ws.phones, g.serverId ?? 'local').filter((p) => p.groupId === g.id)

  return {
    /** 新建：名字不能空、同一台服务器上不能重名。建好返回 true。 */
    create: async (name: string, sid: string): Promise<boolean> => {
      const n = name.trim()
      if (!n) { message.info('先填个分组名'); return false }
      if (sameServer(sid).some((g) => g.name === n)) { message.warning(`已经有叫「${n}」的分组了`); return false }
      await ws.saveGroup({ name: n, color: '#2f6bff', serverId: sid })
      message.success(`已新建分组「${n}」`)
      return true
    },
    /** 改名：空的、重名的不改，返回 false（输入框可以据此恢复原名）。 */
    rename: async (g: Group, name: string): Promise<boolean> => {
      const n = name.trim()
      if (n === g.name) return true
      if (!n) { message.warning('分组名不能空'); return false }
      if (sameServer(g.serverId ?? 'local').some((x) => x.id !== g.id && x.name === n)) { message.warning(`已经有叫「${n}」的分组了`); return false }
      await ws.saveGroup({ ...g, name: n })
      return true
    },
    recolor: (g: Group, color: string) => ws.saveGroup({ ...g, color }),
    /** 删除：先确认，组里的手机变成未分组（手机本身不动）。 */
    remove: (g: Group) => {
      const n = phonesIn(g).length
      modal.confirm({
        title: `删除分组「${g.name}」？`, content: n ? `组里的 ${n} 台手机会变成未分组，手机本身不受影响。` : '这个分组是空的。',
        okText: '删除', okButtonProps: { danger: true }, cancelText: '取消',
        onOk: () => ws.removeGroup(g.id, g.serverId ?? 'local')
      })
    },
    /** 这个分组里有几台手机。 */
    countOf: (g: Group) => phonesIn(g).length
  }
}

/** 「新建分组」输入条：预填下一个名字，直接点新建或改了再建。分组页、分组管理小窗口共用。 */
export function NewGroupBar({ sid, width = 360, autoFocus }: { sid: string; width?: number | string; autoFocus?: boolean }) {
  const ws = useWorkspace()
  const actions = useGroupActions()
  const groups = onServer(ws.groups, sid)
  const suggested = nextGroupName(groups)
  const [name, setName] = useState(suggested)
  const touched = useRef(false)
  const input = useRef<InputRef>(null)
  // 没自己改过：分组变了（刚建了一个 / 换了服务器）就跟着换成下一个预填名
  useEffect(() => { if (!touched.current) setName(suggested) }, [suggested])
  const add = async () => {
    if (await actions.create(name, sid)) { touched.current = false; setName(nextGroupName([...groups, { name: name.trim() }])) }
    else input.current?.focus()
  }
  return (
    <Space.Compact style={{ width, maxWidth: '100%' }}>
      <Input ref={input} autoFocus={autoFocus} prefix={<TeamOutlined />} value={name} maxLength={30} placeholder="新分组名" title="已经帮你填好名字，可以直接新建，也可以改了再建"
        onChange={(e) => { touched.current = true; setName(e.target.value) }} onFocus={(e) => e.target.select()} onPressEnter={() => void add()} />
      <Button type="primary" icon={<PlusOutlined />} onClick={() => void add()}>新建分组</Button>
    </Space.Compact>
  )
}
