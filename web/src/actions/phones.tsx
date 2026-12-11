import { App, Input, Table } from 'antd'
import { batchUpload, type BatchResult } from '@/data/api'
import { blocksStart } from '@/data/consistency'
import { useWorkspace } from '@/data/store'
import type { Phone } from '@/data/types'

/**
 * 手机操作：全软件只有这一份（2026-12-12 用户：「功能在底层做一份，哪个页面要用就把按钮接过来，别每个页面各写一套」）。
 * 云机页（卡片 / 列表 / 批量）、多控页、单台手机窗口、分组页的开关机、重启、一键新机、重置、删除、改名、装 APK / 传文件都接这里。
 * 确认框怎么说、有错误的手机能不能开、删多台要不要算题，都只在这里定——改一处所有页面一起变。
 *
 * 统一下来的规矩：
 * - 开机：有错误没解决的跳过并提示（以前分组页「全部开机」不查）；
 * - 关机：一次关好几台先确认（以前只有分组页确认）；
 * - 一键新机：先确认；重置 / 刷机 / 删除：红色确认，一次好几台还要算一道题防手滑（以前只有多控页算题）；
 * - 装 APK / 传文件：只发给开着的手机，按手机所在的服务器分开传（以前单台窗口没认服务器），全成功报一句，有失败的列出来。
 *
 * track：多控页要把操作记进「任务列表」，传进来就由它负责执行和记录；不传就直接执行、出错弹提示。
 */
export type Track = (what: string, ids: string[], fn: () => Promise<unknown>) => Promise<void>

const DANGER = { okButtonProps: { danger: true }, cancelText: '取消' }

export function usePhoneActions(opts: { track?: Track } = {}) {
  const ws = useWorkspace()
  const { message, modal } = App.useApp()
  const byId = (id: string) => ws.phones.find((p) => p.id === id)
  // 标题里的「谁」：一台 =「名字」（书名号前后不空格），好几台 = 前面空一格的「 N 台云手机」
  const who = (ids: string[]) => (ids.length === 1 ? `「${byId(ids[0])?.name ?? ids[0]}」` : ` ${ids.length} 台云手机`)
  const isOn = (id: string) => byId(id)?.status === 'running'
  const run = (what: string, ids: string[], fn: () => Promise<unknown>) =>
    opts.track ? opts.track(what, ids, fn) : fn().then(() => undefined, (e: Error) => { message.error(e.message) })
  const need = (ids: string[]) => { if (!ids.length) message.warning('先勾选手机'); return ids.length > 0 }

  /** 危险操作的确认：一台直接红色确认；好几台再加一道算术题。 */
  const dangerConfirm = (title: string, content: string, okText: string, onOk: () => unknown, many: boolean) => {
    if (!many) { modal.confirm({ title, content, okText, ...DANGER, onOk }); return }
    const a = 2 + Math.floor(Math.random() * 18), b = 2 + Math.floor(Math.random() * 18)
    let answer = ''
    modal.confirm({
      title, okText, ...DANGER,
      content: <div><p>{content}</p><p>一次好几台，防误操作请算一下：<b>{a} + {b} = ?</b></p><Input autoFocus onChange={(e) => { answer = e.target.value }} /></div>,
      onOk: () => {
        if (Number(answer.trim()) !== a + b) { message.error('算错了，没有执行'); return }
        return onOk()
      }
    })
  }

  const start = (ids: string[]) => {
    if (!need(ids)) return
    const ok = ids.filter((id) => { const p = byId(id); return p && !blocksStart(ws.issuesOf(p)) })
    const skipped = ids.length - ok.length
    if (!ok.length) { message.warning(ids.length === 1 ? '这台有错误没解决，禁止开机：点「参数」看「检查」' : '选中的手机都有错误没解决，禁止开机'); return }
    if (skipped) message.warning(`开机 ${ok.length} 台，${skipped} 台有错误被跳过`)
    else if (!opts.track && ok.length > 1) message.success(`开机 ${ok.length} 台（一台一台开，不会同时启动）`)
    void run('开机', ok, () => ws.setStatus(ok, 'running'))
  }

  const stop = (ids: string[]) => {
    if (!need(ids)) return
    const go = () => run('关机', ids, () => ws.setStatus(ids, 'stopped'))
    if (ids.length === 1) { void go(); return }
    modal.confirm({ title: `关掉 ${ids.length} 台云手机？`, okText: '关机', cancelText: '取消', onOk: go })
  }

  const restart = (ids: string[]) => {
    const r = ids.filter(isOn)
    if (!r.length) { message.warning(ids.length ? '选中的手机没有在运行的' : '先勾选手机'); return }
    void run('重启', r, async () => { await ws.setStatus(r, 'stopped'); await ws.setStatus(r, 'running') })
  }

  const renew = (ids: string[]) => {
    if (!need(ids)) return
    modal.confirm({
      title: `一键新机${who(ids)}？`, okText: '换新身份', cancelText: '取消',
      content: '把序列号、WiFi / 蓝牙 MAC、Android ID、广告 ID 等「随机」身份重新生成一遍（锁定的字段不变），机型、App 数据、代理都保留。重启后生效。',
      onOk: () => run('一键新机', ids, () => ws.renewPhones(ids))
    })
  }

  /** 重置；给 androidVersion 就是刷机（换安卓版本，同样清空数据）。 */
  const reset = (ids: string[], androidVersion?: number) => {
    if (!need(ids)) return
    dangerConfirm(
      androidVersion ? `把${who(ids)}${ids.length > 1 ? ' ' : ''}刷成 Android ${androidVersion}？` : `重置${who(ids)}？`,
      '手机里的 App、账号登录、相册全部清空，恢复成刚创建的样子。旧数据挪到服务器回收站，误操作还能找回。参数和代理不变。',
      androidVersion ? '刷机' : '重置',
      () => run(androidVersion ? '刷机' : '重置', ids, () => ws.resetPhones(ids, androidVersion)),
      ids.length > 1
    )
  }

  /** 删除；onDone 给页面清掉勾选之类。 */
  const remove = (ids: string[], onDone?: () => void) => {
    if (!need(ids)) return
    dangerConfirm(`删除${who(ids)}？`, '数据（账号登录状态、App、相册）一起删除；服务器上会先挪到回收站，误删还能找回。', '删除',
      () => { onDone?.(); return run('删除', ids, () => ws.removePhones(ids)) }, ids.length > 1)
  }

  const rename = (p: Phone) => {
    let v = p.name
    modal.confirm({
      title: `重命名「${p.name}」`, icon: null, okText: '保存', cancelText: '取消',
      content: <Input autoFocus defaultValue={p.name} maxLength={40} onChange={(e) => { v = e.target.value }} onFocus={(e) => e.target.select()} />,
      onOk: () => {
        const n = v.trim()
        if (!n) { message.warning('名字不能空，没有改'); return }
        if (n !== p.name) return ws.assign([p.id], { name: n })
      }
    })
  }

  /**
   * 装 APK / 传文件（图片视频进相册，其他进下载目录）：只发给开着的手机，文件每台服务器只上传一次。
   * onProgress 给页面显示进度。全成功报一句；有失败的弹窗列出来（记任务的页面由任务列表显示）。
   */
  const send = async (kind: 'apk' | 'file', file: File | undefined, ids: string[], onProgress?: (text: string) => void) => {
    if (!file) return
    const on = ids.filter(isOn)
    const skipped = ids.length - on.length
    if (!on.length) { message.warning(ids.length === 1 ? '手机没在运行，先开机' : '选中的手机都没在运行，先开机'); return }
    const what = kind === 'apk' ? '安装' : '上传'
    let results: BatchResult[] = []
    await run(`${what} ${file.name}`, on, async () => {
      try {
        onProgress?.(`${file.name} 上传中 0%`)
        results = await batchUpload(kind, on, file, (pct) => onProgress?.(pct < 100 ? `${file.name} 上传中 ${pct}%` : `上传完了，正在${what}${on.length > 1 ? `到 ${on.length} 台手机` : ''}…`))
      } finally { onProgress?.('') }
      const bad = results.filter((r) => !r.ok)
      if (opts.track && bad.length) throw new Error(`${bad.length} 台失败：${bad.map((r) => r.error).join('；')}`)
    })
    if (opts.track || !results.length) return
    const bad = results.filter((r) => !r.ok)
    const extra = skipped ? `（另有 ${skipped} 台没开机，跳过）` : ''
    if (!bad.length) {
      message.success(kind === 'apk' ? `已安装 ${file.name}${on.length > 1 ? `到 ${on.length} 台` : ''}${extra}`
        : on.length === 1 && results[0]?.path ? `已上传到 ${results[0].path}${extra}` : `已上传 ${file.name} 到 ${on.length} 台${extra}`)
      return
    }
    modal.warning({
      title: `${what} ${file.name}：成功 ${results.length - bad.length} / ${results.length} 台${extra}`, width: 520,
      content: <Table size="small" pagination={false} rowKey="id" dataSource={bad} columns={[
        { title: '手机', render: (_, r: BatchResult) => byId(r.id)?.name ?? r.id },
        { title: '原因', render: (_, r: BatchResult) => r.error }
      ]} />
    })
  }

  return { start, stop, restart, renew, reset, remove, rename, send }
}
