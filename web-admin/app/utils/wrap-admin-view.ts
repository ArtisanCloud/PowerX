import { defineAsyncComponent, defineComponent, h, type Component } from 'vue'
import { useAdminInterface } from '~/composables/useAdminInterface'

export function wrapAdminView(standard: Component, load: () => Promise<{ default: Component }>) {
  const custom = defineAsyncComponent(load)
  return defineComponent({
    inheritAttrs: false,
    setup(_, { attrs, slots }) {
      const { active } = useAdminInterface()
      return () => h(active.value ? custom : standard, attrs, slots)
    },
  })
}
