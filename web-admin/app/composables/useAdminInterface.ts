export interface AdminMenuGroup {
  title: string
  items: Array<string | { id: string; title?: string; icon?: string; fallbackId?: string }>
}

export interface AdminProfile {
  id: string
  name: string
  manifestDigest: string
  groups: AdminMenuGroup[]
}

export function useAdminInterface() {
  const config = useRuntimeConfig().public
  const profile = config.adminProfile as AdminProfile | null
  const ops = config.adminEntry === 'ops'
  const { status } = useSetupStatus()
  const pinned = config.adminEntryPinned === true
  const active = computed(() => !ops && !!profile && (pinned ? status.value?.configured === true : status.value?.admin_interface === profile.id))
  return { ops, pinned, profile, active }
}
