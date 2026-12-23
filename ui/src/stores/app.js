import { ref } from 'vue'
import { defineStore } from 'pinia'
import axios from 'axios'
import { formatBytes } from '@/helper/unit'
export const useAppStore = defineStore('app', () => {
  const source = ref()
  const sessionId = ref()
  // The resume token is the credential of the session: the backend only
  // hands the session back to a client that presents it. It is minted
  // with the session and only ever arrives through the SSE stream of
  // that very session.
  const sessionToken = ref()
  // `connecting` is only true on the very first connection, before
  // we have ever received a `Config` event. Once we have, transient
  // SSE drops must NOT toggle the loading screen back on -- flipping
  // `connecting` would unmount every <InfoCard/>, <UtilitiesCard/>,
  // <SpeedtestCard/>, <TrafficCard/> in App.vue's v-else branch and
  // look like a full page refresh to the user.
  const connecting = ref(true)
  // `ready` flips to true the first time the server sends us a
  // `Config` event. From then on we treat reconnects as transparent.
  const ready = ref(false)
  const config = ref()
  const drawerWidth = ref()
  const memoryUsage = ref()
  let timer = ''

  // SSE subscription registry.
  //
  // The store owns the EventSource, and a reconnect replaces that
  // object: the old connection is closed and a new EventSource is
  // created. Components that had called `source.addEventListener()`
  // directly kept their listeners on the *old* object, so after the
  // first reconnect they never saw another event -- the Ping table
  // stayed empty and the PingEnd that ends the run never arrived.
  //
  // Components therefore subscribe through `onEvent(name, handler)`.
  // The store keeps the handlers and re-wires them onto every new
  // connection, so a reconnect is transparent to them.
  const listeners = new Map()
  const dispatchers = new Map()

  const handleResize = () => {
    let width = window.innerWidth
    if (width > 800) {
      drawerWidth.value = 800
    } else {
      drawerWidth.value = width
    }
  }
  window.addEventListener('resize', handleResize)
  handleResize()

  const reconnectEventSource = () => {
    clearTimeout(timer)
    // Keep the handle: without it the clearTimeout above is a no-op
    // and two errors inside the same second schedule two reconnects --
    // two live EventSource objects for one tab.
    timer = setTimeout(() => {
      setupEventSource()
    }, 1000)
  }

  // wireEvent attaches the dispatcher of an event name to the given
  // connection. The dispatcher fans the event out to every registered
  // handler.
  const wireEvent = (eventSource, name) => {
    if (dispatchers.has(name)) return
    const dispatcher = (e) => {
      const handlers = listeners.get(name)
      if (!handlers) return
      // Copy first: a handler may unsubscribe itself while running.
      for (const handler of [...handlers]) handler(e)
    }
    dispatchers.set(name, dispatcher)
    eventSource.addEventListener(name, dispatcher)
  }

  // unwireEvent detaches the dispatcher of an event name from the
  // current connection.
  const unwireEvent = (name) => {
    const dispatcher = dispatchers.get(name)
    if (!dispatcher) return
    if (source.value) {
      source.value.removeEventListener(name, dispatcher)
    }
    dispatchers.delete(name)
  }

  // onEvent subscribes to an SSE event and returns the unsubscribe
  // function. The subscription survives a reconnect: the store re-wires
  // the handler onto the new connection.
  const onEvent = (name, handler) => {
    let handlers = listeners.get(name)
    if (!handlers) {
      handlers = new Set()
      listeners.set(name, handlers)
    }
    handlers.add(handler)
    if (source.value) {
      wireEvent(source.value, name)
    }
    // The handle removes the handler from the set it was added to, not
    // from whatever set holds the name now: a stale handle must not
    // unsubscribe a later registration of the same handler.
    const own = handlers
    return () => {
      own.delete(handler)
      if (own.size === 0 && listeners.get(name) === own) {
        listeners.delete(name)
        unwireEvent(name)
      }
    }
  }

  const setupEventSource = () => {
    // Only the very first attempt should show the loading screen.
    // After we have at least one successful `Config` event, SSE
    // reconnects happen in-place without touching the UI.
    if (!ready.value) {
      connecting.value = true
    }
    // On a reconnect, ask the backend to reuse our existing session
    // id so long-running consumers (Librespeed worker, IPerf3,
    // shell websocket, etc.) keep talking to the same session map
    // entry. The backend keeps the very same session object (and the
    // work running under it) alive across the reconnect. Without
    // `resume` the backend would mint a fresh UUID on every reconnect
    // (~30s) and any in-flight request against the old id would
    // start returning 400 "Invalid session".
    // The token is sent along with the id: the backend refuses to
    // resume a session whose token does not match, so a session id
    // alone is not enough to take a session over.
    const eventSource = new EventSource(
      sessionId.value && sessionToken.value
        ? `./session?resume=${sessionId.value}&token=${sessionToken.value}`
        : './session'
    )
    // Re-wire the component subscriptions onto the new connection. The
    // previous EventSource is closed and its listeners are gone with
    // it, so without this the components would never see another
    // event after a reconnect.
    //
    // The old dispatchers are detached from the previous connection
    // first: dropping them from the map alone would leave them
    // attached to a connection that is still open, and they would
    // then fan the events out twice.
    const previous = source.value
    for (const [name, dispatcher] of dispatchers) {
      if (previous) {
        previous.removeEventListener(name, dispatcher)
      }
    }
    dispatchers.clear()

    // Publish the new connection before wiring: a component that
    // subscribes from here on must attach to the new object.
    source.value = eventSource

    for (const name of listeners.keys()) {
      wireEvent(eventSource, name)
    }

    eventSource.addEventListener('SessionId', (e) => {
      sessionId.value = e.data
      console.log('session', e.data)
    })

    eventSource.addEventListener('SessionToken', (e) => {
      sessionToken.value = e.data
    })

    eventSource.addEventListener('Config', (e) => {
      config.value = JSON.parse(e.data)
      ready.value = true
      connecting.value = false
    })

    eventSource.addEventListener('MemoryUsage', (e) => {
      // The payload is the raw byte count as a string; it is converted
      // here so the store holds a number and not the raw event data.
      memoryUsage.value = formatBytes(Number(e.data))
    })

    eventSource.onerror = function () {
      eventSource.close()
      // Only flip back to the loading state if we never connected
      // successfully. Otherwise the user just sees a slightly stale
      // page for ~1s while we reconnect.
      if (!ready.value) {
        connecting.value = true
      }
      console.log('SSE disconnected')
      reconnectEventSource()
    }
  }

  setupEventSource()

  const requestMethod = (method, data = {}, signal = null) => {
    let axiosConfig = {
      timeout: 1000 * 120, // 请求超时时间
      headers: {
        session: sessionId.value
      }
    }

    if (signal != null) {
      axiosConfig.signal = signal
    }

    const _axios = axios.create(axiosConfig)

    return new Promise((resolve, reject) => {
      _axios
        .get('./method/' + method, { params: data })
        .then((response) => {
          if (response.data.success) {
            resolve(response.data)
            return
          }
          reject(response)
        })
        .catch((error) => {
          if (error.code == 'ERR_CANCELED') {
            reject(error)
            return
          }
          console.error(error)
          reject(error)
        })
    })
  }

  return {
    //vars
    source,
    onEvent,
    sessionId,
    sessionToken,
    connecting,
    config,
    drawerWidth,
    memoryUsage,

    //methods
    requestMethod
  }
})
