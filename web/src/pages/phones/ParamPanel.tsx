import { ImportOutlined, LockOutlined, ReloadOutlined, UnlockOutlined } from '@ant-design/icons'
import { App, Button, Collapse, Input, InputNumber, Modal, Select, Space, Tag, Tooltip } from 'antd'
import { useMemo, useState } from 'react'
import { api } from '@/data/api'
import { catalog, fieldsOfGroup, formatValue, resolveField } from '@/data/catalog'
import { checkPhone, type Issue } from '@/data/consistency'
import { randomValue } from '@/data/random'
import { useWorkspace } from '@/data/store'
import type { FieldDef, FieldMode, FieldSetting, Phone } from '@/data/types'


/** 参数面板：每个字段都能看到实际值，也都能改（字段清单来自 profiles/fields.json）。 */
export function ParamPanel({ phone, onSaved }: { phone: Phone; onSaved?: (restartNeeded: boolean) => void }) {
  const ws = useWorkspace()
  const { message } = App.useApp()
  const [draft, setDraft] = useState<Record<string, FieldSetting>>(phone.fields)
  const [modelId, setModelId] = useState(phone.modelId)
  const [importOpen, setImportOpen] = useState(false)
  const [dumpText, setDumpText] = useState('')
  const [importing, setImporting] = useState(false)

  const doImport = async () => {
    if (!dumpText.trim()) { message.warning('请先粘贴真机的 getprop 输出'); return }
    setImporting(true)
    try {
      const res = await api.importParams(phone.id, dumpText, phone.serverId)
      await ws.refresh()
      setImportOpen(false); setDumpText('')
      message.success(`导入成功：套了 ${res.imported.length} 项身份（${res.imported.join('、')}）${res.missing?.length ? `；dump 里没找到：${res.missing.join('、')}` : ''}。重启这台安卓后生效`)
    } catch (e) {
      message.error((e as Error).message)
    } finally {
      setImporting(false)
    }
  }
  const draftPhone: Phone = { ...phone, fields: draft, modelId }
  const model = ws.models.find((m) => m.id === modelId)
  const ctx = { phone: draftPhone, model, proxy: ws.proxyOf(phone), host: ws.hostOf(phone) }
  const issues = checkPhone({ ...ctx, others: ws.phones })
  const flagged = new Map<string, 'error' | 'warning'>()
  for (const issue of issues) for (const key of issue.fields ?? []) if (issue.level !== 'info' && flagged.get(key) !== 'error') flagged.set(key, issue.level as 'error' | 'warning')

  const changed = useMemo(() => {
    const keys = new Set([...Object.keys(draft), ...Object.keys(phone.fields)])
    return [...keys].filter((key) => JSON.stringify(draft[key]) !== JSON.stringify(phone.fields[key]))
  }, [draft, phone.fields])
  const restartNeeded = modelId !== phone.modelId || changed.some((key) => catalog.fields.find((f) => f.key === key)?.apply === 'restart')

  const setField = (key: string, next: FieldSetting) => setDraft((d) => ({ ...d, [key]: next }))
  const settingOf = (field: FieldDef): FieldSetting => draft[field.key] ?? { mode: field.modes[0] }

  const randomizeAll = () => {
    setDraft((d) => {
      const next = { ...d }
      for (const field of catalog.fields) {
        const s = next[field.key] ?? { mode: field.modes[0] }
        if (s.mode === 'random' && !s.locked) next[field.key] = { ...s, value: randomValue(field, model) }
      }
      return next
    })
  }

  return (
    <div className="pp-params">
      <div className="pp-params-head">
        <Space wrap>
          <span className="pp-muted">机型</span>
          <Select
            style={{ width: 260 }}
            value={modelId}
            onChange={setModelId}
            options={ws.models.map((m) => ({ value: m.id, label: `${String(m.values.marketName)}（${String(m.values.model)}）` }))}
            optionRender={(opt) => {
              // 机型显卡和板子相同 = 一致档（绿色，最稳）；否则伪装档（灰色）。按任一在线板子的显卡比。
              const boardGpus = new Set(ws.hosts.filter((h) => h.online && h.gpuFamily !== 'software').map((h) => h.gpuFamily))
              const cons = boardGpus.has(String(ws.models.find((m) => m.id === opt.value)?.gpuFamily))
              return <span>{opt.label}{cons ? <Tag color="green" style={{ marginInlineStart: 6 }}>一致</Tag> : <Tag style={{ marginInlineStart: 6 }}>伪装</Tag>}</span>
            }}
          />
          <Tooltip title="所有「随机」模式、没锁定的字段重新生成一次（相当于一键新机，不改机型）"><Button icon={<ReloadOutlined />} onClick={randomizeAll}>随机字段全部重新生成</Button></Tooltip>
          <Tooltip title="粘贴一份真机的 getprop 输出（买来的「真机参数」或自己扒的真机 dump），自动把品牌/型号/指纹/序列号/MAC 等身份套到这台手机上"><Button icon={<ImportOutlined />} onClick={() => setImportOpen(true)}>导入真机身份（真机参数）</Button></Tooltip>
        </Space>
      </div>

      <Modal
        open={importOpen}
        title="导入真机身份（真机参数）"
        onCancel={() => setImportOpen(false)}
        onOk={() => void doImport()}
        okText="导入"
        confirmLoading={importing}
        width={620}
        destroyOnHidden
      >
        <div className="pp-muted" style={{ marginBottom: 8 }}>
          粘贴真机的 <b>getprop</b> 输出（格式 <code>[ro.product.brand]: [POCO]</code>，或 <code>ro.x=y</code>）。只套身份字段（品牌/型号/设备代号/指纹/序列号/WiFi·蓝牙 MAC/芯片），不碰 CPU/显卡/屏幕（那些跟机型/板子走）。<br />
          建议：先在上方选一个芯片/显卡接近的机型（都 Mali-G610），再导入身份，否则 CPU/显卡会和导入的型号对不上。重启这台安卓后生效。
        </div>
        <Input.TextArea value={dumpText} onChange={(e) => setDumpText(e.target.value)} rows={12} placeholder={'[ro.product.brand]: [Redmi]\n[ro.product.model]: [23049RAD8C]\n[ro.product.device]: [sapphire]\n[ro.build.fingerprint]: [Redmi/sapphire/...:user/release-keys]\n[ro.serialno]: [...]\n...'} />
      </Modal>

      <IssueSummary issues={issues} />

      <Collapse
        defaultActiveKey={[catalog.groups[0]?.key].filter(Boolean)}
        ghost
        items={catalog.groups.map((group) => ({
          key: group.key,
          label: <b>{group.label}</b>,
          children: (
            <div className="pp-field-table">
              {fieldsOfGroup(group.key).map((field) => {
                const setting = settingOf(field)
                const value = resolveField(field, { ...ctx, phone: { ...draftPhone, fields: { ...draft, [field.key]: setting } } })
                const flag = flagged.get(field.key) ?? (field.key === 'model' ? flagged.get('model') : undefined)
                return (
                  <div key={field.key} className={`pp-field-row ${flag ? `pp-flag-${flag}` : ''} ${changed.includes(field.key) ? 'pp-changed' : ''}`}>
                    <div className="pp-field-label">
                      {field.label}
                      {field.note && <Tooltip title={field.note}><span className="pp-help">?</span></Tooltip>}
                    </div>
                    <div className="pp-field-value">
                      <FieldEditor field={field} setting={setting} display={formatValue(value, field)} onChange={(v) => setField(field.key, { ...setting, value: v })} />
                    </div>
                    <div className="pp-field-mode">
                      {field.modes.length > 1 && !field.readonly ? (
                        <Select
                          size="small"
                          style={{ width: 112 }}
                          value={setting.mode}
                          onChange={(mode: FieldMode) => {
                            const seeded = mode === 'random' ? randomValue(field, model) : mode === 'manual' ? (setting.value ?? (value as unknown)) : setting.value
                            setField(field.key, { ...setting, mode, value: seeded })
                          }}
                          options={field.modes.map((m) => ({ value: m, label: catalog.modes[m] }))}
                        />
                      ) : <span className="pp-muted pp-small">{catalog.modes[setting.mode]}</span>}
                      {setting.mode === 'random' && !setting.locked && (
                        <Tooltip title="重新随机"><Button size="small" type="text" icon={<ReloadOutlined />} onClick={() => setField(field.key, { ...setting, value: randomValue(field, model) })} /></Tooltip>
                      )}
                      {setting.mode === 'random' && (
                        <Tooltip title={setting.locked ? '已锁定：一键新机时不变' : '锁定：一键新机时不变'}>
                          <Button size="small" type="text" icon={setting.locked ? <LockOutlined /> : <UnlockOutlined />} onClick={() => setField(field.key, { ...setting, locked: !setting.locked })} />
                        </Tooltip>
                      )}
                    </div>
                    <div className="pp-field-apply">
                      <span className={`pp-apply pp-apply-${field.apply}`}>{catalog.apply[field.apply]}</span>
                      {field.stage === 'later' && <Tag color="orange">后期</Tag>}
                    </div>
                  </div>
                )
              })}
            </div>
          )
        }))}
      />

      <div className="pp-params-foot">
        <span className="pp-muted">{changed.length || modelId !== phone.modelId ? `改了 ${changed.length + (modelId !== phone.modelId ? 1 : 0)} 项${restartNeeded ? '，部分要重启这台安卓才生效' : ''}` : '没有改动'}</span>
        <Space>
          <Button onClick={() => { setDraft(phone.fields); setModelId(phone.modelId) }} disabled={!changed.length && modelId === phone.modelId}>撤销</Button>
          <Button type="primary" disabled={!changed.length && modelId === phone.modelId} onClick={() => { ws.saveFields(phone.id, draft, { modelId }); onSaved?.(restartNeeded) }}>
            {restartNeeded && phone.status === 'running' ? '保存并重启' : '保存'}
          </Button>
        </Space>
      </div>
    </div>
  )
}

function FieldEditor({ field, setting, display, onChange }: { field: FieldDef; setting: FieldSetting; display: string; onChange: (value: unknown) => void }) {
  if (setting.mode !== 'manual' || field.readonly) return <span className={display === '—' ? 'pp-muted' : 'pp-mono'}>{display}</span>
  const value = setting.value
  if (field.type === 'int' || field.type === 'float') {
    return <InputNumber size="small" style={{ width: 160 }} min={field.min} max={field.max} step={field.type === 'float' ? 0.1 : 1} value={typeof value === 'number' ? value : undefined} onChange={(v) => onChange(v ?? undefined)} addonAfter={field.unit} />
  }
  if (field.type === 'enum' && field.options) {
    return <Select size="small" style={{ width: 160 }} value={value as string} onChange={onChange} options={field.options.map((o) => ({ value: o, label: o }))} />
  }
  if (typeof value === 'object' && value !== null) {
    return <Input.TextArea size="small" autoSize value={JSON.stringify(value)} onChange={(e) => { try { onChange(JSON.parse(e.target.value)) } catch { /* 等用户输完 */ } }} />
  }
  return <Input size="small" value={value === undefined ? '' : String(value)} onChange={(e) => onChange(e.target.value)} placeholder={field.pattern ? `格式：${field.pattern}` : undefined} />
}

/**
 * 检查结果收成一行：「2 个错误 · 3 个提醒 · 2 条说明  展开」，点开才列出每一条
 * （以前每条一个大色块，五六条就把参数挤到屏幕外）。
 */
function IssueSummary({ issues }: { issues: Issue[] }) {
  const [open, setOpen] = useState(false)
  const errors = issues.filter((i) => i.level === 'error').length
  const warnings = issues.filter((i) => i.level === 'warning').length
  const infos = issues.filter((i) => i.level === 'info').length
  const tone = errors ? 'bad' : warnings ? 'warn' : 'ok'
  const parts = [errors && `${errors} 个错误`, warnings && `${warnings} 个提醒`, infos && `${infos} 条说明`].filter(Boolean)
  const sorted = [...issues].sort((a, b) => LEVEL_ORDER[a.level] - LEVEL_ORDER[b.level])
  return (
    <div className={`pp-issuebar pp-issuebar-${tone}`}>
      <div className="pp-issuebar-line">
        <span className={`pp-stag pp-stag-${tone}`}><i />{parts.length ? parts.join(' · ') : '检查没发现问题'}</span>
        <Tooltip title="这些参数建手机时已经自动配好、每台也都唯一，一般不用改。想改哪一项再动哪一项：「跟随机型」= 跟机型走；「按真实范围」= 每台随机生成（↻ 换一个、🔒 锁定）。改完——关机的下次开机生效，开机中的点右侧「重启生效」。">
          <span className="pp-issuebar-hint">参数已自动配好，一般不用改 <span className="pp-help">?</span></span>
        </Tooltip>
        {issues.length > 0 && <Button size="small" type="link" onClick={() => setOpen((v) => !v)}>{open ? '收起' : '看详情'}</Button>}
      </div>
      {open && (
        <ul className="pp-issuebar-list">
          {sorted.map((i) => <li key={i.code} className={`pp-issue-${i.level}`}>{i.message}</li>)}
        </ul>
      )}
    </div>
  )
}
const LEVEL_ORDER: Record<Issue['level'], number> = { error: 0, warning: 1, info: 2 }
