import { useEffect, useState } from 'react'
import { profileEditorValue, type AdminHarnessProfile } from '../harness-profile'

const initialConfiguration = () => JSON.stringify({
  id: 'research-codex', name: '科研 Codex', provider: 'codex', model: '', policy: 'review',
  workspaceRoot: '/data/harness-workspaces', apps: ['fastppt', 'fastwrite', 'fastfigure', 'fastharness'],
  subjects: ['https://cas.fastrd.io|FASTCAS_SUBJECT'], maxConcurrentRuns: 2,
}, null, 2)

export function HarnessSettings() {
  const [execution, setExecution] = useState<{available:boolean;isolation:string}|null>(null)
  const [profiles, setProfiles] = useState<AdminHarnessProfile[]>([])
  const [error, setError] = useState(''), [notice, setNotice] = useState(''), [busy, setBusy] = useState(false)
  const [version, setVersion] = useState(0), [config, setConfig] = useState(initialConfiguration)
  async function refresh() {
    const response = await fetch('/api/harness-admin/v1/profiles')
    const body = await response.json()
    if (!response.ok) throw new Error(body.error?.message ?? 'Harness 运行时尚未连接')
    setProfiles(body)
    const status = await fetch('/api/harness-admin/v1/status')
    const runtime = await status.json()
    if (!status.ok || !runtime.execution) { setExecution(null); throw new Error('无法确认 Harness 执行隔离状态，请检查运行时版本和连接') }
    setExecution(runtime.execution)
  }
  useEffect(() => { void refresh().catch(e => setError(e.message)) }, [])
  async function save() {
    setBusy(true); setError(''); setNotice('')
    try {
      const profile = JSON.parse(config)
      const response = await fetch('/api/harness-admin/v1/profiles', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ profile, expectedVersion: version }),
      })
      const result = await response.json()
      if (!response.ok) throw new Error(result.error?.code === 'VERSION_CONFLICT'
        ? '配置已被修改，请刷新列表后重新选择该配置，再合并修改。' : result.error?.message ?? '保存失败')
      setVersion(result.version)
      delete profile.env
      setConfig(JSON.stringify(profile, null, 2))
      await refresh(); setNotice('配置已保存，后续任务使用新版本。')
    } catch (e) { setError(e instanceof Error ? e.message : '保存失败') }
    finally { setBusy(false) }
  }
  return <section className="space-y-3 rounded-xl border border-line p-4">
    <div className="flex items-center justify-between gap-3"><h2 className="font-medium">FastHarness 云端配置</h2><div className="flex gap-2">
      <button className="btn" disabled={busy} onClick={() => { setConfig(initialConfiguration()); setVersion(0); setError(''); setNotice('') }}>新配置</button>
      <button className="btn" disabled={busy} onClick={() => { void refresh().catch(e => setError(e.message)) }}>刷新列表</button>
    </div></div>
    <p className="text-[12.5px] text-muted">FastPPT、FastWrite、FastFigure 与独立客户端共用版本化配置。模型密钥保留在服务器；subject 使用 FastCAS issuer 与用户 sub 的精确绑定。</p>
    {execution && <p role="status" className={execution.available && execution.isolation === 'container' ? 'text-sm text-muted' : 'text-sm text-bad'}>{execution.available && execution.isolation === 'container' ? '隔离容器与固定镜像可用；具体配置仍需通过任务验收。' : '云端执行尚未就绪：请配置隔离容器及固定镜像；不会回退到主机执行。'}</p>}
    {error && <p role="alert" className="text-bad text-sm">{error}</p>}
    {notice && <p role="status" className="text-sm text-muted">{notice}</p>}
    <div className="space-y-2">{profiles.map(p => <div key={p.id} className="flex items-center justify-between gap-3 text-sm">
      <span>{p.name} · {p.provider} · {p.model}{p.hasSecrets ? ' · 已配置密钥' : ''}</span>
      <button className="btn" disabled={busy} onClick={() => { setVersion(p.version); setConfig(profileEditorValue(p)); setError(''); setNotice('') }}>编辑版本 {p.version}</button>
    </div>)}</div>
    <label className="block text-sm">完整配置（不提供 env 时保留既有密钥；env: {'{}'} 清空）
      <textarea className="input mt-2 font-mono text-xs" rows={14} value={config} onChange={e => setConfig(e.target.value)} spellCheck={false}/>
    </label>
    <p className="text-xs text-muted">{version === 0 ? '正在创建新配置' : `基于版本 ${version} 编辑；保存时检查版本冲突`}</p>
    <button className="btn-primary" disabled={busy} onClick={() => { void save() }}>{busy ? '保存中…' : '保存统一配置'}</button>
  </section>
}
