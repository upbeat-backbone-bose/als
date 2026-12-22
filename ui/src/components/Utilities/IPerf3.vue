<script setup>
import { onMounted, onUnmounted } from 'vue'
import { useAppStore } from '@/stores/app'
import '@xterm/xterm/css/xterm.css'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import Copy from '../Copy.vue'
import { useI18n } from 'vue-i18n'

const appStore = useAppStore()
const { t } = useI18n({ useScope: 'global' })
const working = ref(false)
const port = ref(0)
const timeout = ref(0)
const timeoutPercentage = ref(0)

const terminal = new Terminal()
const terminalRef = ref()
const fitAddon = new FitAddon()

const handlePortChange = (e) => {
  port.value = e.data
}

const handleMessage = (e) => {
  fitAddon.fit()
  for (var line of e.data.split('\n')) {
    terminal.writeln(line)
  }
}

onMounted(() => {
  terminal.loadAddon(fitAddon)
  terminal.open(toRaw(terminalRef.value))
  fitAddon.fit()
})

let abortController = markRaw(new AbortController())

// The unsubscribe handles of the SSE subscriptions. They are held here
// (instead of calling source.removeEventListener directly) so the
// subscription survives an SSE reconnect: the store re-wires the
// handler onto the new connection.
let unsubscribePort = null
let unsubscribeStream = null

const subscribeIperf3Events = () => {
  unsubscribePort = appStore.onEvent('Iperf3', handlePortChange)
  unsubscribeStream = appStore.onEvent('Iperf3Stream', handleMessage)
}

const unsubscribeIperf3Events = () => {
  if (unsubscribePort) {
    unsubscribePort()
    unsubscribePort = null
  }
  if (unsubscribeStream) {
    unsubscribeStream()
    unsubscribeStream = null
  }
}

const startServer = async () => {
  working.value = true
  terminal.clear()
  port.value = null

  abortController = new AbortController()
  subscribeIperf3Events()

  try {
    await appStore.requestMethod('iperf3/server', {}, abortController.signal)
  } catch {}

  working.value = false
}
const stopServer = () => {
  unsubscribeIperf3Events()
  abortController.abort('Unmounted')
  terminal.writeln(t('iperf3_server_stopped'))
}
onUnmounted(() => {
  stopServer()
})
</script>

<template>
  <n-flex vertical class="h-full">
    <n-button
      :block="true"
      :type="working ? 'error' : 'primary'"
      ghost
      @click="!working ? startServer() : stopServer()"
    >
      <span v-if="!working"> {{ t('iperf3_start_server') }} </span>
      <span v-else> {{ t('iperf3_stop_server') }} </span>
    </n-button>
    <n-progress
      v-show="timeout != 0"
      class="rotate-180"
      type="line"
      :percentage="100 - timeoutPercentage"
      :show-indicator="false"
    />
    <n-alert v-if="working && port" :title="t('iperf3_connect_help')" type="info">
      <n-space vertical>
        <template v-if="appStore.config?.public_ipv4">
          <!-- IPv4 -->
          <Copy :value="'iperf3 -c ' + appStore.config.public_ipv4 + ' -p ' + port"
            >iperf3 -c {{ appStore.config.public_ipv4 }} -p {{ port }}</Copy
          >
        </template>
        <template v-if="appStore.config?.public_ipv6">
          <!-- IPv6 -->
          <Copy :value="'iperf3 -c ' + appStore.config.public_ipv6 + ' -p ' + port"
            >iperf3 -c {{ appStore.config.public_ipv6 }} -p {{ port }}</Copy
          >
        </template>
      </n-space>
    </n-alert>
    <div ref="terminalRef" class="grow" />
  </n-flex>
</template>
