import assert from 'node:assert/strict'
import test from 'node:test'
import { profileEditorValue } from '../src/harness-profile.ts'

test('editing a stored profile preserves its entire policy and strips secrets and metadata', () => {
  const profile = {
    id: 'paper-codex', name: 'Paper', provider: 'codex', model: 'example', version: 7, hasSecrets: true,
    env: { API_KEY: 'fixture-secret' }, policy: 'workspace', workspaceRoot: '/srv/paper',
    subjects: ['https://cas.example.test|alice'], apps: ['fastwrite'],
    skills: { write: { name: 'Write', path: '/skills/write', version: '2' } },
    args: ['--example'], maxConcurrentRuns: 3, timeoutMs: 90000,
  }
  const { version, hasSecrets, env, ...configuration } = profile
  assert.deepEqual(JSON.parse(profileEditorValue(profile)), configuration)
  assert(!profileEditorValue(profile).includes('fixture-secret'))
  assert.equal(profile.env.API_KEY, 'fixture-secret')
})
