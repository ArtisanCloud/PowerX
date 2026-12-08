import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref, shallowRef } from 'vue'
import { expect, it, vi } from 'vitest'
import { wrapAdminView } from '~/utils/wrap-admin-view'

const active = ref(false)
vi.mock('~/composables/useAdminInterface', () => ({ useAdminInterface: () => ({ active }) }))

it('keeps exposed methods available through the parent ref when the selected view changes', async () => {
  const panel = (name: string) => defineComponent({
    setup(_, { expose }) {
      expose({ open: () => name })
      return () => h('div', name)
    },
  })
  const wrapped = wrapAdminView(panel('standard'), async () => ({ default: panel('customer') }))
  const child = shallowRef()
  const parent = mount(defineComponent({ setup: () => () => h(wrapped, { ref: child }) }))
  expect(child.value.open()).toBe('standard')
  active.value = true
  await nextTick()
  await flushPromises()
  expect(child.value.open()).toBe('customer')
  active.value = false
  await nextTick()
  expect(child.value.open()).toBe('standard')
  parent.unmount()
})
