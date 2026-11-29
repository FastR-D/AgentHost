export interface AdminHarnessProfile {
  id: string
  name: string
  version: number
  provider: string
  model: string
  hasSecrets: boolean
  [key: string]: unknown
}

/** Edit the exact stored policy and ACL; never fill fields from another form. */
export function profileEditorValue(profile: AdminHarnessProfile): string {
  const { version: _version, hasSecrets: _hasSecrets, env: _env, ...configuration } = profile
  return JSON.stringify(configuration, null, 2)
}
