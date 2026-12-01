import { toast } from '@yusufceng1z/ding'
import { readonly, shallowRef } from 'vue'

const SUCCESS_DURATION_MS = 4000
const ERROR_DURATION_MS = 6000

const host = shallowRef<HTMLElement>()
const dialogs: HTMLElement[] = []
export const notificationHost = readonly(host)

function setNotificationHost(element: HTMLElement | undefined) {
  if (host.value === element) return
  host.value = element
  toast.resume()
}

export function useDialogNotificationHost(element: HTMLElement) {
  dialogs.push(element)
  setNotificationHost(element)
  return () => {
    const index = dialogs.lastIndexOf(element)
    if (index < 0) return
    dialogs.splice(index, 1)
    setNotificationHost(dialogs.at(-1))
  }
}

export const notificationView = {
  state: toast.getState,
  subscribe: toast.subscribe,
  pause: toast.pause,
  resume: toast.resume,
  dismiss: toast.dismiss,
}

export const notify = {
  success(message: string) {
    toast.success(message, { duration: SUCCESS_DURATION_MS })
  },
  error(message: string) {
    toast.error(message, { duration: ERROR_DURATION_MS })
  },
}
