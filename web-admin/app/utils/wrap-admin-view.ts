import { defineAsyncComponent, defineComponent, h, shallowRef, type Component, type ComponentPublicInstance } from 'vue'
import { useAdminInterface } from '~/composables/useAdminInterface'

export function wrapAdminView(standard: Component, load: () => Promise<{ default: Component }>) {
  const custom = defineAsyncComponent(async () => (await load()).default)
  return defineComponent({
    inheritAttrs: false,
    setup(_, { attrs, slots, expose }) {
      const { active } = useAdminInterface()
      const view = shallowRef<ComponentPublicInstance | null>(null)
      // Parent template refs must follow the selected view, including defineExpose methods.
      expose(new Proxy({}, {
        has: (target, key) => Reflect.has(target, key) || (!!view.value && Reflect.has(view.value, key)),
        get: (target, key) => Reflect.has(target, key) ? Reflect.get(target, key) : view.value && Reflect.get(view.value, key),
        set: (target, key, value) => view.value && Reflect.has(view.value, key)
          ? Reflect.set(view.value, key, value)
          : Reflect.set(target, key, value),
      }))
      return () => h(active.value ? custom : standard, { ...attrs, ref: view }, slots)
    },
  })
}
