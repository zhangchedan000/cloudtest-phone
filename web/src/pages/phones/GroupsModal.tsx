import { DeleteOutlined } from '@ant-design/icons'
import { ColorPicker, Input, Modal, Button, Table } from 'antd'
import { useState } from 'react'
import { NewGroupBar, useGroupActions } from '@/actions/groups'
import { LOCAL } from '@/data/api'
import { onServer, ServerSelect } from '@/components/ServerSelect'
import { useWorkspace } from '@/data/store'
import type { Group } from '@/data/types'

/** 多控页的「分组管理」小窗口：新建、改名、改颜色、删除——全部接 actions/groups.tsx，和「分组」页同一份。 */
export function GroupsModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const ws = useWorkspace()
  const ga = useGroupActions()
  const [sid, setSid] = useState(LOCAL)
  return (
    <Modal open={open} title="分组管理" footer={null} onCancel={onClose} destroyOnHidden>
      <div style={{ marginBottom: 12 }}><ServerSelect value={sid} onChange={setSid} /></div>
      <div style={{ marginBottom: 12 }}><NewGroupBar sid={sid} width="100%" autoFocus /></div>
      <Table<Group>
        rowKey="id"
        size="small"
        pagination={false}
        dataSource={onServer(ws.groups, sid)}
        columns={[
          { title: '颜色', width: 60, render: (_, g) => <ColorPicker size="small" value={g.color} onChangeComplete={(c) => void ga.recolor(g, c.toHexString())} /> },
          { title: '名称', render: (_, g) => <Input size="small" defaultValue={g.name} key={g.name} maxLength={30} onPressEnter={(e) => (e.target as HTMLInputElement).blur()}
            onBlur={(e) => { const el = e.target; void ga.rename(g, el.value).then((ok) => { if (!ok) el.value = g.name }) }} /> },
          { title: '设备', width: 60, render: (_, g) => `${ga.countOf(g)} 台` },
          { title: '', width: 50, render: (_, g) => <Button size="small" danger icon={<DeleteOutlined />} onClick={() => ga.remove(g)} /> }
        ]}
      />
    </Modal>
  )
}
