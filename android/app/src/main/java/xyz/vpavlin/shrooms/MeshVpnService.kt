package xyz.vpavlin.shrooms

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.VpnService
import android.os.Build
import android.os.SystemClock
import android.system.OsConstants
import android.util.Log
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import mobile.Mobile

/**
 * Holds the tunnel. Everything mesh-related happens in Go; this class exists
 * because three things are only reachable from Android: the TUN descriptor,
 * socket protection, and staying alive in the background.
 */
class MeshVpnService : VpnService() {

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    /**
     * One session transition at a time.
     *
     * Every path in here — a connect, a reconnect, the watchdog, Android
     * restarting a sticky service, a BOOT_COMPLETED and a MY_PACKAGE_REPLACED
     * arriving together — ends in the same three steps, and they must not
     * interleave. The check that used to guard them was `Mobile.running()`
     * read *before* launching the coroutine, so two intents a moment apart both
     * saw "not running" and both proceeded.
     *
     * That was not merely a duplicate: establish() replaces the VPN interface
     * and revokes the previous descriptor, and it runs before Mobile.start().
     * So the second attempt tore down a working tunnel, then failed with
     * "already running", leaving the live session writing to a descriptor
     * Android had already revoked — which looks exactly like the delivery node
     * failing to start.
     */
    private val sessionLock = Mutex()

    /**
     * Every connect, reconnect and disconnect is numbered as it arrives, and a
     * disconnect records its number in [stopAt].
     *
     * A start or restart that was queued on [sessionLock] before a disconnect
     * arrived is then dropped when it finally gets the lock, instead of
     * rebuilding the tunnel the user just asked to be rid of. A connect tapped
     * AFTER the disconnect has a higher number and still runs. Without this, a
     * watchdog restart queued ahead of the disconnect brought everything back
     * the moment the disconnect finished.
     */
    private val requests = java.util.concurrent.atomic.AtomicLong()
    @Volatile
    private var stopAt = 0L

    /** The last summary pushed to the home-screen widget. See poll(). */
    private var lastWidgetLine = ""
    private var tunnel: android.os.ParcelFileDescriptor? = null

    // Watches the underlying (non-VPN) network so the DNS forwarder can be told
    // when its resolvers change. See watchNetworks.
    private var netCallback: ConnectivityManager.NetworkCallback? = null

    /**
     * When the underlying network last changed, for the watchdog.
     *
     * Volatile because it is written from ConnectivityManager's callback thread
     * and read from the watchdog coroutine.
     */
    @Volatile
    private var networkChangedAt = 0L

    /**
     * The non-VPN networks with internet the callback has been told of, for
     * hasUsableNetwork. Written from ConnectivityManager's callback thread.
     */
    private val usableNetworks = java.util.concurrent.ConcurrentHashMap.newKeySet<Network>()

    /**
     * When the watchdog's current hold began (0: not holding), and which one,
     * so a long hold reaches the diagnostics log. See noteHold.
     */
    private var holdingSince = 0L
    private var holdingFor = ""
    private var holdNoted = 0L
    private var lastHold = ""

    /**
     * When the watchdog began holding for a changing network, until the plane
     * works again or the watchdog acts: the clock NETWORK_SETTLE_MAX runs on.
     * Not the hold's own clock, which restarts whenever the hold is broken.
     */
    private var settlingSince = 0L

    // The addresses last handed to the core (Mobile.networkChanged), so it is
    // told only when they change. The callback fires for every INTERNET
    // network — cellular too, while on Wi-Fi — and on every link-properties
    // change, IPv6 temporary-address rotation and DNS updates included; each
    // call forgets the reflexive addresses peers reported, which a phone behind
    // NAT needs, and announces again. Null when a session starts, so its first
    // call always goes through.
    @Volatile private var lastAddresses: String? = null

    /** When the watchdog last said it was holding off because the device is offline. */
    private var offlineNoted = 0L

    /**
     * Rebuilds for a stalled rendezvous plane since it last worked. A field,
     * not the watchdog's own state: each rebuild starts a new poll loop.
     * See the stall branch in poll().
     */
    private var stallRebuilds = 0

    /**
     * Whether this process has already rebuilt the tunnel to recover names.
     *
     * Once only. A rebuild that does not restore them — a config with no
     * usable key, say — would otherwise repeat on every network event, which
     * is a tunnel that drops every time you walk past a wifi access point.
     */
    private var rebuiltForNames = false

    companion object {
        const val ACTION_CONNECT = "xyz.vpavlin.shrooms.CONNECT"
        const val ACTION_DISCONNECT = "xyz.vpavlin.shrooms.DISCONNECT"

        /**
         * Rebuild the tunnel from the config, in one ordered step.
         *
         * Not a disconnect followed by a connect from the caller: those are two
         * intents and the second can be handled before the first has finished,
         * which left the service stopped and the user looking at a Connect
         * button they had not asked for.
         */
        const val ACTION_RECONNECT = "xyz.vpavlin.shrooms.RECONNECT"

        /**
         * The least time between two restarts for a dead delivery library.
         * Wall-clock and persisted (see noteLibraryRestart), unlike the
         * cooldowns below, because the restart ends the process.
         */
        private const val LIBRARY_RESTART_FLOOR = 30 * 60_000L

        /** How long the rendezvous plane may be down before rebuilding it. */
        private const val STALL_BEFORE_RECONNECT = 5 * 60_000L

        /** And how long to leave it alone afterwards. */
        private const val REVIVE_COOLDOWN = 15 * 60_000L

        /**
         * How long after a network change to treat a disconnected rendezvous
         * plane as recovery rather than as a fault.
         *
         * Long enough for the delivery node to find peers on the new network,
         * which is a bootstrap rather than a reconnect; short enough that a
         * node still wedged afterwards is dealt with in the same session.
         */
        private const val NETWORK_SETTLE = 3 * 60_000L

        /**
         * The longest the watchdog holds for a network that keeps changing.
         *
         * NETWORK_SETTLE restarts on every change, and in a poor signal area
         * mobile data comes and goes every few minutes: on 2026-11-03 a phone
         * whose delivery died after an airplane-mode toggle stayed dead for
         * hours, tunnels up, never restarted. A network that has not settled
         * in this long is not going to; the node still has to be dealt with.
         */
        private const val NETWORK_SETTLE_MAX = 15 * 60_000L
        private const val SETTLING = "network still settling"

        /**
         * How often to say "still offline" while the watchdog holds off.
         *
         * Said at all because the alternative is a log that goes silent for
         * hours and gives no way to tell "waiting for a network" from "hung".
         */
        private const val OFFLINE_LOG_EVERY = 10 * 60_000L
        private const val CHANNEL = "mesh"
        private const val NOTIFICATION_ID = 1

        /**
         * A second notification, for the case where the process is about to
         * end and cannot promise to come back.
         *
         * Separate from the foreground-service notification deliberately: that
         * one belongs to the service and disappears with it, which is precisely
         * when somebody most needs to be told something.
         */
        private const val GONE_NOTIFICATION_ID = 2

        /** This phone's membership running out. Its own id, so it outlives the service's. */
        private const val DUE_NOTIFICATION_ID = 3

        /** At most one due notification a day, persisted across process restarts. */
        private const val DUE_NOTIFY_EVERY = 24 * 60 * 60_000L
        private const val TAG = "shrooms"

        /** MTU 1280: the IPv6 minimum, which no path may fragment below. */
        // 1280, the IPv6 minimum, which is a floor rather than a choice: the
        // overlay is IPv6 and nothing smaller is legal.
        //
        // It is not enough for a relayed packet. A relay adds 86 bytes on top
        // of WireGuard's own, so a minimum-size overlay packet is 1426 on the
        // wire, and a phone on mobile data commonly sits behind a path carrying
        // about 1250. Large relayed transfers therefore stall until path MTU
        // discovery exists — see internal/wg/tun_linux.go and
        // docs/relay-mtu.md.
        private const val MTU = 1280
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_DISCONNECT -> {
                stop()
                return START_NOT_STICKY
            }
            ACTION_RECONNECT -> {
                restart("reconnect asked for")
                return START_STICKY
            }
            else -> start()
        }
        // STICKY so Android brings the tunnel back if it kills us for memory.
        return START_STICKY
    }

    private fun start() {
        val dir = filesDir.absolutePath
        if (!Mobile.configured(dir)) {
            MeshState.fail("not configured yet")
            stopSelf()
            return
        }

        // Called before taking the lock, and unconditionally: Android requires
        // a foreground notification within seconds of the service starting,
        // whether or not this particular call turns out to have work to do.
        startForeground(NOTIFICATION_ID, notification("Connecting…"))

        val seq = requests.incrementAndGet()
        scope.launch {
            sessionLock.withLock {
                if (seq < stopAt) {
                    Log.i(TAG, "a disconnect arrived after this connect; not connecting")
                    return@withLock
                }
                // Re-checked here, inside the lock, which is the only place the
                // answer stays true long enough to act on.
                if (Mobile.running()) {
                    Log.i(TAG, "already connected; ignoring a second connect")
                    MeshState.update(Mobile.statusJSON())
                    return@withLock
                }
                startInline()
            }
        }
    }

    /** The body of start(), so a restart can run it in its own sequence. */
    private suspend fun startInline() {
        val dir = filesDir.absolutePath
        run {
            try {
                val overlay = Mobile.overlayAddress(dir)
                if (overlay.isEmpty()) throw IllegalStateException("no overlay address; config unreadable")

                // Route only the mesh prefix. Routing everything would make this
                // a full-tunnel VPN, which it is not — other traffic must keep
                // using the normal network.
                val prefix = overlay.substringBeforeLast(":").let { MeshState.prefixOf(overlay) }

                val builder = Builder()
                    .setSession("Shrooms")
                    .setMtu(MTU)
                    .setBlocking(false)

                // An address and routes for every mesh (ADR-015).
                //
                // Go decides what these are, because it is where the identities
                // and the address derivation live — and a mesh whose route is
                // missing looks like a mesh that silently does not work, with
                // nothing in the log to say so.
                var installed = 0
                runCatching {
                    val arr = org.json.JSONArray(Mobile.meshesJSON(dir))
                    for (i in 0 until arr.length()) {
                        val m = arr.getJSONObject(i)
                        val ov = m.optString("overlay")
                        val pfx = m.optString("prefix")
                        if (ov.isEmpty() || !pfx.contains("/")) continue
                        // A mesh that is switched off is still listed, because
                        // the UI shows its address — but claiming its prefix
                        // here would pull that traffic into a tunnel with no
                        // instance behind it, where it is dropped rather than
                        // refused.
                        if (m.optBoolean("disabled")) continue
                        builder.addAddress(ov, 128)
                        builder.addRoute(pfx.substringBefore("/"), pfx.substringAfter("/").toInt())

                        // The synthetic IPv4 side, per mesh: browsers ask for A
                        // records, and each mesh owns its own block.
                        val v4 = m.optString("v4")
                        val v4b = m.optString("v4_block")
                        if (v4.isNotEmpty() && v4b.contains("/")) {
                            builder.addAddress(v4, 32)
                            builder.addRoute(v4b.substringBefore("/"), v4b.substringAfter("/").toInt())
                        }
                        installed++
                        Log.i(TAG, "mesh ${m.optString("label")} at $ov ($pfx), v4 $v4b")
                    }
                }.onFailure { Log.w(TAG, "could not read the mesh list: ${it.message}") }

                if (installed == 0) {
                    // The single-mesh fallback, for a config this build cannot
                    // enumerate. Better than a tunnel with no addresses at all.
                    builder.addAddress(overlay, 128)
                    builder.addRoute(prefix, 48)
                    val v4 = Mobile.overlayV4(dir)
                    val v4Range = Mobile.overlayV4Range()
                    if (v4.isNotEmpty() && v4Range.contains("/")) {
                        builder.addAddress(v4, 32)
                        builder.addRoute(v4Range.substringBefore("/"), v4Range.substringAfter("/").toInt())
                    }
                }


                // Let everything that is not the mesh bypass the tunnel.
                //
                // This is the trap that cost three builds and looked like a DNS
                // bug every time. A VpnService BLOCKS an address family it has
                // an address for unless traffic matches a route — and it blocks
                // families it has no address for outright. Ours is IPv6-only
                // and routes one /48, so every IPv4 packet on the device was
                // being dropped: name servers are usually IPv4, so it presented
                // as "DNS does not work" while the actual fault was that
                // nothing but the mesh could send anything at all.
                //
                // allowFamily lets each family bypass; the /48 route still
                // captures the mesh, because routes take precedence.
                builder.allowFamily(OsConstants.AF_INET)
                builder.allowFamily(OsConstants.AF_INET6)

                // Names. The resolver answers in the tun read path, before
                // WireGuard sees the packet — Android routes queries for a
                // VPN's DNS server through the VPN, so a socket bound to our
                // own address could never receive them.
                //
                // Only claimed when we can also forward: addDnsServer hands us
                // EVERY query the device makes, so a resolver that only knows
                // .mesh removes name resolution entirely.
                val upstream = underlyingDnsServers()
                val dnsAddr = Mobile.dnsAddress(dir)
                if (upstream.isNotEmpty() && dnsAddr.isNotEmpty()) {
                    // NOT our own address: one the interface holds is delivered
                    // locally and never reaches the tun, so nothing could answer.
                    builder.addDnsServer(dnsAddr)
                    builder.addSearchDomain(Mobile.dnsSuffix(dir))
                    Log.i(TAG, "resolver at $dnsAddr")
                    MeshState.names(dnsAddr)
                } else {
                    Log.w(TAG, "no upstream resolvers; leaving DNS alone")
                    MeshState.names("")
                    MeshState.log("WARN", "mesh names unavailable: could not read the network's resolvers")
                }

                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    // Our own traffic must not be captured by our own tunnel.
                    builder.addDisallowedApplication(packageName)
                }

                val pfd = builder.establish()
                    ?: throw IllegalStateException("VpnService.establish() returned null — permission revoked?")
                tunnel = pfd

                // Mark the session running BEFORE starting, and say what
                // happened to the last one.
                //
                // The marker is removed only by stop(), which is the deliberate
                // path — the stop action and onRevoke. Deliberately NOT in
                // onDestroy: Android calls that when it tears the service down
                // itself, so clearing it there would record every kill as a
                // clean exit and hide the thing this exists to catch.
                val version = runCatching {
                    packageManager.getPackageInfo(packageName, 0).versionName ?: "?"
                }.getOrDefault("?")
                runCatching { Mobile.sessionStarted(dir, version) }
                    .getOrNull()
                    ?.takeIf { it.isNotEmpty() }
                    ?.let {
                        Log.w(TAG, it)
                        MeshState.log("WARN", it)
                    }

                // Go dups this, so closing it here later is safe.
                lastAddresses = null
                // Here, where the session lives, so a clip says so with the
                // app's screens closed (ADR-083). The application context:
                // the core holds the listener past this service.
                val app = applicationContext
                Mobile.setClipListener(object : mobile.ClipListener {
                    override fun onClip(clipJSON: String?) {
                        if (clipJSON != null) Clips.notifyArrived(app, clipJSON)
                    }
                })
                Mobile.start(pfd.fd.toLong(), dir, upstream, protector, logger)
                setUnderlying()
                watchNetworks()
                watchScreen()

                MeshState.connected(overlay)
                notify("Connected · $overlay")
                poll()
            } catch (t: Throwable) {
                Log.e(TAG, "start failed", t)
                // The class name matters as much as the message: a null message
                // on a bare exception otherwise reports nothing at all.
                val what = t.message.takeUnless { it.isNullOrBlank() } ?: t.javaClass.simpleName
                MeshState.fail(what)
                MeshState.log("ERROR", "start failed: $what")
                t.stackTrace.take(4).forEach { MeshState.log("ERROR", "  at $it") }
                stop()
            }
        }
    }

    /**
     * The resolvers of the network underneath the tunnel.
     *
     * Read before establish() would also work, but it must be the UNDERLYING
     * network rather than ours: querying our own resolver through itself is a
     * loop. Android has no split-DNS, so we receive every query the device
     * makes and must forward what is not ours — without these the phone loses
     * name resolution entirely the moment the VPN comes up.
     */
    private fun underlyingDnsServers(): String = try {
        val cm = getSystemService(ConnectivityManager::class.java)

        fun isUsable(net: Network): Boolean {
            val caps = cm?.getNetworkCapabilities(net) ?: return false
            return caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) &&
                caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
        }
        fun dnsOf(net: Network?): List<String> =
            net?.let { cm?.getLinkProperties(it)?.dnsServers }
                ?.mapNotNull { it.hostAddress } ?: emptyList()

        // The network actually carrying traffic comes first, and the others
        // only after it.
        //
        // Order matters more than it looks. The forwarder tries each resolver
        // in turn with a timeout, so an unreachable one at the head of the list
        // costs that timeout on every single query — and Android reacts to a
        // slow resolver by dropping it, taking .mesh names with it. A phone
        // holding wifi and mobile data at once yields both sets, and only one
        // of them is reachable.
        //
        // activeNetwork is consulted but never trusted: once our own VpnService
        // is up it IS the active network, and its resolver is us. Hence the
        // NOT_VPN check before using it, and the scan as a fallback.
        val active = cm?.activeNetwork?.takeIf { isUsable(it) }
        val ordered = buildList {
            addAll(dnsOf(active))
            (cm?.allNetworks ?: emptyArray())
                .filter { it != active && isUsable(it) }
                .forEach { addAll(dnsOf(it)) }
        }.distinct()

        Log.i(TAG, "upstream resolvers: $ordered (active=${active != null})")
        ordered.joinToString(",")
    } catch (t: Throwable) {
        // Needs ACCESS_NETWORK_STATE, and a SecurityException here must not
        // take the tunnel down — it only means no mesh names.
        Log.w(TAG, "could not read upstream resolvers: ${t.message}")
        ""
    }

    /**
     * Forwards to VpnService.protect.
     *
     * Without this the sockets carrying rendezvous and disco traffic would be
     * routed into the tunnel that depends on them, and nothing would work with
     * no error anywhere. Go refuses to continue if this returns false.
     */
    private val protector = object : mobile.Protector {
        override fun protect(fd: Long): Boolean {
            // Qualified deliberately: an unqualified protect() here reads as a
            // call to this very method, and the day Kotlin resolves it that way
            // it is an infinite recursion rather than a socket being protected.
            val ok = this@MeshVpnService.protect(fd.toInt())
            if (!ok) Log.e(TAG, "failed to protect socket $fd")
            return ok
        }
    }

    private val logger = object : mobile.Logger {
        override fun log(level: String, message: String) {
            when (level) {
                "ERROR" -> Log.e(TAG, message)
                "WARN" -> Log.w(TAG, message)
                else -> Log.i(TAG, message)
            }
            MeshState.log(level, message)
        }
    }

    /** Polls the Go status snapshot for the UI. Cheap: a map read and a marshal. */
    private fun poll() {
        scope.launch {
            var healthy = SystemClock.elapsedRealtime()
            var revived = 0L
            var lastLine = ""
            val power = getSystemService(Context.POWER_SERVICE) as android.os.PowerManager
            while (Mobile.running()) {
                MeshState.update(Mobile.statusJSON())
                val s = MeshState.snapshot.value
                maybeNotifyDue(s)
                // Posted when its line changes: it was posted every 2 s,
                // the same text, two binder calls each time (2026-11-09).
                if (s.connected) s.notificationLine().let { if (it != lastLine) { notify(it); lastLine = it } }

                // Only when the line changes. A widget redraw is cheap and a
                // launcher redraw is not, and the summary is stable for
                // minutes at a time — pushing it every two seconds would spend
                // somebody's battery on a string that has not changed.
                val line = s.notificationLine()
                if (line != lastWidgetLine) {
                    lastWidgetLine = line
                    ShroomsWidget.refresh(this@MeshVpnService)
                }

                // Watchdog on the rendezvous plane.
                //
                // When it stops, tunnels keep carrying traffic and nothing
                // else changes — announces simply stop arriving, every peer
                // ages out, and the screen fills with devices marked offline
                // that are all perfectly fine. It looks like the mesh died and
                // it is really the one plane that discovers it.
                //
                // Rebuilding the session is what fixed it by hand every time,
                // so do that rather than wait to be asked. The cooldown is
                // long because a reconnect is disruptive and a network that is
                // genuinely gone will not be fixed by another one.
                val now = SystemClock.elapsedRealtime()
                val held = holdingFor
                holdingFor = ""
                when {
                    // The delivery library itself has stopped taking requests
                    // — the one fault the branches below cannot see, because
                    // the library goes on reporting Connected while it
                    // happens, and a reported-OK plane counts as healthy. The
                    // core only says so after five minutes of the dead-thread
                    // signature across calls of two kinds, with a repair
                    // having failed the same way (waku.Liveness). Seen on the
                    // VPS on 2026-10-01; a phone has the same library.
                    //
                    // Only with a usable network, and at most once per
                    // LIBRARY_RESTART_FLOOR — persisted, because hardRestart
                    // ends the process and would take an in-memory cooldown
                    // with it, letting a library that dies on every start
                    // restart the app in a loop.
                    s.connected && s.rendezvous.libraryDead && hasUsableNetwork() &&
                        libraryRestartAllowed() -> {
                        noteLibraryRestart()
                        hardRestart("delivery library unreachable: ${s.rendezvous.libraryEvidence}")
                    }

                    // Deaf: traffic arriving, none of it ours, for long enough
                    // (mesh.Health.Silent) — the other fault a reported-OK
                    // plane hides, since other applications' traffic is what
                    // makes it OK. A phone came up like that on 2026-10-05 and
                    // heard nothing for at least 24 minutes, its tunnels fine
                    // and nothing new learnt. The desktop's cure is a new
                    // process, and the node outlives a session here, so so is
                    // the phone's — under the same persisted floor.
                    s.connected && s.rendezvous.deaf && hasUsableNetwork() &&
                        libraryRestartAllowed() -> {
                        noteLibraryRestart()
                        hardRestart("rendezvous deaf: ${s.rendezvous.problem.ifEmpty { "nothing of ours heard" }}")
                    }

                    !s.connected || s.rendezvous.ok -> {
                        healthy = now
                        settlingSince = 0L
                        if (s.rendezvous.ok) stallRebuilds = 0
                    }

                    // Offline is not a fault, and the cure for a fault makes it
                    // worse.
                    //
                    // With both radios off, rendezvous reports Disconnected —
                    // correctly, there is nothing to connect to — and the
                    // branch below read that as a wedged delivery node and
                    // killed the process. START_STICKY brought it back, still
                    // offline, still Disconnected, and it killed itself again.
                    // Android backs off a service that keeps dying and
                    // eventually stops restarting it, so the app was gone until
                    // somebody opened it by hand. Observed while testing with
                    // everything switched off.
                    //
                    // So while the device has no usable network, hold the
                    // timer: there is no repair to attempt, and staying alive
                    // is what keeps the network callback registered — the thing
                    // that notices the network coming back. The comment below
                    // already said a network that is genuinely gone will not be
                    // fixed by another restart; this is that sentence enforced.
                    !hasUsableNetwork() -> {
                        if (now - offlineNoted > OFFLINE_LOG_EVERY) {
                            offlineNoted = now
                            Log.i(TAG, "no usable network; not restarting anything until one returns")
                        }
                        noteHold(now, "no usable network")
                        healthy = now
                    }

                    // The network just changed, so being disconnected is
                    // what recovery looks like rather than a fault.
                    //
                    // Same bug as the one above, with a network present. Moving
                    // between wifi and mobile data tears down every connection
                    // the delivery node had, and rebuilding them on the new
                    // network takes time — during which rendezvous correctly
                    // reports Disconnected. The branch below read that as a
                    // wedged node and killed the process. On a flapping
                    // connection that repeated, and from the outside it is
                    // indistinguishable from the app crashing on every network
                    // switch, which is exactly how it was reported.
                    //
                    // Holding the timer while the ground keeps moving is right
                    // for the same reason it is right when there is no network
                    // at all: there is no repair to attempt yet. If the network
                    // settles and the node is genuinely wedged, this stops
                    // firing and the branch below does its job.
                    //
                    // But not for ever: see NETWORK_SETTLE_MAX.
                    now - networkChangedAt < NETWORK_SETTLE &&
                        (settlingSince == 0L || now - settlingSince < NETWORK_SETTLE_MAX) -> {
                        if (settlingSince == 0L) settlingSince = now
                        noteHold(now, SETTLING)
                        healthy = now
                    }

                    now - healthy > STALL_BEFORE_RECONNECT &&
                        now - revived > REVIVE_COOLDOWN -> {
                        revived = now
                        settlingSince = 0L
                        // Two different faults, two different answers.
                        //
                        // "Not connected to any fleet peers" means the
                        // delivery node itself is gone, and rebuilding the
                        // session will not bring it back: the session is
                        // deliberately rebuilt *around* the node, because the
                        // library keeps process-global state and has never
                        // survived being restarted inside a live process. The
                        // thing that has always worked is force-stopping the
                        // app, and that works because it ends the process. So
                        // do that, rather than make someone do it by hand.
                        //
                        // Anything else — subscribed, connected, nothing
                        // arriving — is worth a cheaper try first.
                        // Ending the process is under the same persisted floor
                        // as the other two restarts: a node that is gone again
                        // within half an hour gets the cheaper rebuild, not a
                        // loop of new processes.
                        //
                        // And when rebuilding has already been tried and did
                        // nothing. On 2026-10-31, on mobile data in a poor
                        // signal area, a phone rebuilt every 11-19 minutes for
                        // an hour with "nothing has arrived yet" each time, and
                        // one rebuild left it subscribed to no topics at all:
                        // a rebuild keeps the node, and the node was what was
                        // wrong. Two rebuilds without the plane ever working
                        // in between is the sign; a connection that works
                        // never gets here, since any working moment resets it.
                        if ((s.rendezvous.status == "Disconnected" || stallRebuilds >= 2) &&
                            libraryRestartAllowed()) {
                            noteLibraryRestart()
                            val tried = stallRebuilds
                            stallRebuilds = 0
                            hardRestart(
                                if (s.rendezvous.status == "Disconnected") s.rendezvous.problem
                                else "${s.rendezvous.problem}, after $tried rebuilds did not help"
                            )
                        } else {
                            stallRebuilds++
                            Log.w(TAG, "rendezvous stalled: ${s.rendezvous.problem} — rebuilding")
                            MeshState.log("WARN", "rendezvous stalled, reconnecting")
                            restart("rendezvous stalled: ${s.rendezvous.problem}")
                        }
                    }
                }
                if (holdingFor == "" && held != "") endHold(now, held)
                // Every 2 s while someone may be looking; every 10 s with the
                // screen off, where only the watchdog reads it and its limits
                // are minutes. Each read builds and parses the whole status.
                delay(if (power.isInteractive) 2000 else 10_000)
            }
        }
    }

    /**
     * Note that the watchdog is holding off, in the diagnostics log once the
     * hold has lasted OFFLINE_LOG_EVERY and again every OFFLINE_LOG_EVERY.
     *
     * Holds went only to Android's own log, so diagnostics from a phone whose
     * delivery stayed dead for hours (2026-11-03) could not say whether the
     * watchdog had seen the fault and waited or never seen it.
     */
    private fun noteHold(now: Long, why: String) {
        if (holdingSince == 0L || why != lastHold) {
            holdingSince = now
            holdNoted = now
            lastHold = why
        }
        holdingFor = why
        if (now - holdNoted >= OFFLINE_LOG_EVERY) {
            holdNoted = now
            val min = (now - holdingSince) / 60_000
            runCatching {
                Mobile.noteWatchdog(filesDir.absolutePath, "holding for $min min: $why (${usableNetworks.size} networks)")
            }
        }
    }

    private fun endHold(now: Long, why: String) {
        val min = (now - holdingSince) / 60_000
        if (min * 60_000 >= OFFLINE_LOG_EVERY) {
            runCatching { Mobile.noteWatchdog(filesDir.absolutePath, "stopped holding after $min min: $why") }
        }
        holdingSince = 0L
        lastHold = ""
    }

    /**
     * Rebuild the tunnel after a config change, in order.
     *
     * One coroutine, because stop() and start() each launch their own: calling
     * them in sequence returned immediately from both and started the new
     * session while the old one was still being torn down, which left the
     * tunnel up and carrying nothing until the app was force-stopped.
     *
     * The rendezvous node stays running throughout. Stopping and starting it is
     * the part that does not survive repetition — the library keeps
     * process-global state — and there is nothing to gain from a few seconds of
     * silence.
     */
    private fun restart(why: String) {
        val seq = requests.incrementAndGet()
        scope.launch {
            sessionLock.withLock {
                if (seq < stopAt) {
                    Log.i(TAG, "a disconnect arrived after this reconnect; not reconnecting")
                    return@withLock
                }
                // A rebuild, not a kill: said so before the next start reads
                // the marker (Mobile.sessionStarted).
                runCatching { Mobile.sessionRebuilt(filesDir.absolutePath, why) }
                runCatching { Mobile.stopForRestart() }
                    .onFailure { Log.e(TAG, "stop for restart", it) }
                runCatching { tunnel?.close() }
                tunnel = null
                MeshState.disconnected()
                startInline()
            }
        }
    }

    /**
     * End the process, and let Android start it again.
     *
     * The service is START_STICKY and a restart arrives with a null intent,
     * which connects — so this is a few seconds of downtime and a delivery
     * node built from nothing, which is the only state it reliably works from.
     *
     * Deliberately not stopSelf() first: that would tell Android the service
     * is finished and no restart is wanted, which is the opposite of this.
     */
    /**
     * Tells the person holding the phone that its own membership is about to
     * end, or has — once a day at most.
     *
     * The phone cannot renew itself: renewal is signed by the mesh's admin key,
     * which is elsewhere. What it can do is make sure the lapse is not a
     * surprise, which is what took k11's services down on 2026-09-25.
     */
    private fun maybeNotifyDue(s: Snapshot) {
        val mine = s.due.filter { it.self }
        if (mine.isEmpty()) return
        val prefs = getSharedPreferences("watchdog", MODE_PRIVATE)
        val now = System.currentTimeMillis()
        if (now - prefs.getLong("due_notified_at", 0L) < DUE_NOTIFY_EVERY) return
        prefs.edit().putLong("due_notified_at", now).apply()

        val text = mine.joinToString("; ") { d ->
            val days = kotlin.math.abs(d.notAfterMs - now) / 86_400_000L
            if (d.expired) "${d.mesh}: expired ${days}d ago" else "${d.mesh}: ends in ${days}d"
        }
        val open = PendingIntent.getActivity(
            this, 3, Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val n = Notification.Builder(this, CHANNEL)
            .setContentTitle("Shrooms membership ending")
            .setContentText(text)
            .setStyle(
                Notification.BigTextStyle().bigText(
                    "$text\n\nAsk the mesh's admin to renew it: " +
                        mine.map { it.fix }.distinct().joinToString(", "),
                ),
            )
            .setSmallIcon(android.R.drawable.stat_notify_error)
            .setContentIntent(open)
            .setAutoCancel(true)
            .build()
        val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        runCatching { mgr.notify(DUE_NOTIFICATION_ID, n) }
    }

    /**
     * Starts the service again [afterMs] from now, from an exact alarm — the
     * one way a foreground service may start from the background on Android
     * 12+ — falling back to an inexact one where exact alarms are not
     * allowed.
     */
    private fun scheduleComeBack(afterMs: Long) {
        val am = getSystemService(android.app.AlarmManager::class.java) ?: return
        val pi = PendingIntent.getForegroundService(
            this, 3, Intent(this, MeshVpnService::class.java).setAction(ACTION_CONNECT),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val at = android.os.SystemClock.elapsedRealtime() + afterMs
        if (android.os.Build.VERSION.SDK_INT < 31 || am.canScheduleExactAlarms()) {
            am.setExactAndAllowWhileIdle(android.app.AlarmManager.ELAPSED_REALTIME_WAKEUP, at, pi)
        } else {
            am.setAndAllowWhileIdle(android.app.AlarmManager.ELAPSED_REALTIME_WAKEUP, at, pi)
        }
    }

    private fun libraryRestartAllowed(): Boolean {
        val last = getSharedPreferences("watchdog", MODE_PRIVATE).getLong("library_restart_at", 0L)
        return System.currentTimeMillis() - last >= LIBRARY_RESTART_FLOOR
    }

    private fun noteLibraryRestart() {
        // commit, not apply: the process is about to end, and apply writes
        // asynchronously — the floor would be lost with it.
        getSharedPreferences("watchdog", MODE_PRIVATE).edit()
            .putLong("library_restart_at", System.currentTimeMillis()).commit()
    }

    private fun hardRestart(why: String) {
        Log.w(TAG, "delivery node is gone ($why) — restarting the process")
        MeshState.log("WARN", "delivery node gone, restarting the app")

        // Say so before dying, because the restart is not guaranteed.
        //
        // This relied on START_STICKY, and START_STICKY is a request rather
        // than a promise: Android backs off a service that keeps dying, and on
        // Android 12 and later a foreground service started from the background
        // may be refused outright. Reported from the field as the app simply
        // not coming back — which, from the outside, is indistinguishable from
        // a crash, because that is what it is.
        //
        // So leave something behind that outlives the process and can start it
        // again. A tap is a user-initiated start, which is allowed when a
        // background one is not, and it is also how somebody finds out that the
        // VPN they thought was running is not.
        runCatching { notifyGone(why) }
        // So the next diagnostics say this end was the watchdog's, not a crash.
        runCatching { Mobile.noteRestart(filesDir.absolutePath, "the watchdog: $why") }

        // Not Mobile.stop(): the process is about to end, which closes every
        // socket and the tunnel anyway, and stopping the delivery library is
        // where it crashed (SIGSEGV in Mobile.stop, 2026-10-04) — a crash
        // Android then counts against restarting the app.
        runCatching { tunnel?.close() }
        // And come back in seconds, not when Android gets round to the sticky
        // restart: on 2026-10-06 that took 10½ minutes, the phone off the mesh
        // throughout. The notification above stays for when even this fails.
        runCatching { scheduleComeBack(3_000L) }
        android.os.Process.killProcess(android.os.Process.myPid())
    }

    /**
     * Posts a notification that survives this process, offering to start again.
     *
     * Its own id, so it is not the foreground-service notification that goes
     * away with the service. Not ongoing, so it can be dismissed by somebody
     * who does not want it back right now.
     */
    private fun notifyGone(why: String) {
        val connect = PendingIntent.getService(
            this, 2, Intent(this, MeshVpnService::class.java).setAction(ACTION_CONNECT),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val n = Notification.Builder(this, CHANNEL)
            .setContentTitle("Shrooms stopped")
            .setContentText("Lost the rendezvous connection and could not rebuild it. Tap to reconnect.")
            .setStyle(
                Notification.BigTextStyle().bigText(
                    "Shrooms lost its connection to the rendezvous plane and could " +
                        "not rebuild it in place, so it restarted itself. If it did " +
                        "not come back, Android declined to start it again — tap to " +
                        "start it.\n\n" + why
                )
            )
            .setSmallIcon(android.R.drawable.stat_notify_error)
            .setContentIntent(connect)
            .setAutoCancel(true)
            .addAction(Notification.Action.Builder(null, "Reconnect", connect).build())
            .build()
        val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        mgr.notify(GONE_NOTIFICATION_ID, n)
    }

    /**
     * Disconnect, visibly at once and in two stages.
     *
     * The Disconnect button used to appear dead. This waited on [sessionLock]
     * behind whatever held it — a connect whose library calls can each take
     * thirty seconds to answer, or a watchdog restart — and said nothing while
     * it waited. Meanwhile the poll loop kept marking the session connected, so
     * the screen showed a live tunnel and the button rearmed to "tap again".
     *
     * Now the screen says "disconnecting" before the wait, anything queued
     * ahead is dropped (see [stopAt]), the tunnel goes first, and the slow part
     * — stopping the delivery node — runs after the user has been told the
     * tunnel is gone.
     */
    private fun stop() {
        val seq = requests.incrementAndGet()
        stopAt = seq
        MeshState.stopping()
        scope.launch {
            sessionLock.withLock {
                // This is the deliberate path — the stop action, and onRevoke
                // when the user turns the VPN off. Saying so here is what makes
                // the absence of it meaningful everywhere else.
                runCatching { Mobile.sessionStopped(filesDir.absolutePath) }
                runCatching { Mobile.stopForRestart() }.onFailure { Log.e(TAG, "stop", it) }
                runCatching { tunnel?.close() }
                tunnel = null
                MeshState.disconnected()
                lastWidgetLine = ""
                ShroomsWidget.refresh(this@MeshVpnService)
                stopForeground(STOP_FOREGROUND_REMOVE)

                runCatching { Mobile.stopNode() }.onFailure { Log.e(TAG, "stop node", it) }

                // Not if a connect arrived meanwhile: stopSelf ends the service,
                // and onDestroy cancels the scope that connect is queued on.
                if (requests.get() == seq) stopSelf()
            }
        }
    }

    override fun onRevoke() {
        // The user turned the VPN off from system settings, or another app took
        // over. Not an error.
        Log.i(TAG, "VPN permission revoked")
        stop()
    }

    /**
     * The screen, for idle (ADR-092): off for five minutes with the mesh
     * unused, the core goes quiet; on, it wakes at once. A receiver registered
     * here, because Android no longer delivers these to the manifest.
     */
    private var screenReceiver: android.content.BroadcastReceiver? = null

    private fun watchScreen() {
        if (screenReceiver != null) return
        val pm = getSystemService(android.os.PowerManager::class.java)
        runCatching { Mobile.setScreenOn(pm.isInteractive) }
        val r = object : android.content.BroadcastReceiver() {
            override fun onReceive(c: android.content.Context, i: android.content.Intent) {
                runCatching { Mobile.setScreenOn(i.action == android.content.Intent.ACTION_SCREEN_ON) }
            }
        }
        val f = android.content.IntentFilter().apply {
            addAction(android.content.Intent.ACTION_SCREEN_ON)
            addAction(android.content.Intent.ACTION_SCREEN_OFF)
        }
        registerReceiver(r, f)
        screenReceiver = r
    }

    override fun onDestroy() {
        screenReceiver?.let { runCatching { unregisterReceiver(it) } }
        screenReceiver = null
        scope.cancel()
        unwatchNetworks()
        runCatching { Mobile.stop() }
        runCatching { Mobile.setClipListener(null) }
        super.onDestroy()
    }

    /**
     * Keeps the DNS forwarder's upstream resolvers current as the phone moves
     * between networks.
     *
     * The list handed to Mobile.start belongs to the network the phone was on
     * at connect. After roaming — mobile data to wifi, typically — those
     * resolvers are unreachable, so every non-mesh query fails slowly against
     * each in turn. Android watches that, decides our resolver is dead, and
     * stops sending it anything at all. Mesh names disappear with it, because
     * the same resolver answers them: the symptom is ".mesh stopped resolving
     * after I changed network" while the tunnel itself is perfectly healthy.
     *
     * Requesting NOT_VPN explicitly, for the same reason underlyingDnsServers
     * does: once our own VpnService is up, it is a network too, and its
     * resolver is us.
     */
    /**
     * Whether this device has a network the delivery node could actually use.
     *
     * Non-VPN deliberately: our own tunnel has INTERNET capability, so counting
     * it would make the answer "yes" the moment the tunnel is up, which is
     * precisely when it is least true.
     *
     * VALIDATED is not required. A captive portal or a network that Android has
     * not finished probing is still a network the node may reach peers over,
     * and a false "offline" here would restore exactly the kill loop this
     * exists to stop. When in doubt, say there is a network and let the
     * watchdog do its job.
     */
    private fun hasUsableNetwork(): Boolean {
        // The callback's own list first: it sees every non-VPN network with
        // internet, where activeNetwork is one network, and null for a moment
        // whenever the default changes. Either saying yes is enough.
        if (usableNetworks.isNotEmpty()) return true
        val cm = getSystemService(ConnectivityManager::class.java) ?: return true
        val caps = runCatching { cm.getNetworkCapabilities(cm.activeNetwork) }.getOrNull()
            ?: return false
        return caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) &&
            !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)
    }

    private fun watchNetworks() {
        if (netCallback != null) return
        val cm = getSystemService(ConnectivityManager::class.java) ?: return

        val request = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .addCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
            .build()

        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                usableNetworks.add(network)
                refresh("available", true)
            }
            override fun onLost(network: Network) {
                usableNetworks.remove(network)
                refresh("lost", true)
            }
            override fun onLinkPropertiesChanged(network: Network, props: LinkProperties) =
                refresh("link properties changed", false)

            private fun refresh(why: String, moved: Boolean) {
                // Before anything else, so the watchdog stops counting a
                // rebuild as a stall even if the work below fails.
                //
                // Only when a network came or went. Link properties change
                // for IPv6 temporary-address rotation and DNS updates too,
                // which tear down nothing, and each one restarted the
                // watchdog's settle hold.
                if (moved) networkChangedAt = SystemClock.elapsedRealtime()

                // Tell the system which network the tunnel actually runs over.
                //
                // Without this a VpnService keeps whatever underlying network it
                // had when establish() was called: after roaming, Android still
                // believes the tunnel runs over the network you left. That
                // affects how it treats the VPN network — its capabilities, its
                // validation state, and its resolver — which is the shape of
                // "names work until I change network".
                //
                // The active non-VPN network is passed explicitly rather than
                // null, so the system is told rather than left to infer.
                setUnderlying()

                // Tell the core our addresses on the new network. The Go side
                // cannot list them itself (Android blocks net.Interfaces for
                // apps), so without this the phone announces no endpoints.
                // Done before the resolver check below, which returns early
                // between networks: an empty list is correct then.
                // Only when they changed (lastAddresses); a call that failed —
                // no session yet — is not recorded, so the next one retries.
                val addrs = underlyingAddresses()
                if (addrs != lastAddresses) {
                    val taken = runCatching { Mobile.networkChanged(addrs) }.getOrDefault(-1L)
                    if (taken >= 0) lastAddresses = addrs
                    Log.i(TAG, "network $why, our addresses now [$addrs] (announcing $taken)")
                }

                val servers = underlyingDnsServers()
                if (servers.isEmpty()) {
                    // Between networks. Mobile.setDNSServers would refuse this
                    // anyway; saying so here is what makes the log readable.
                    Log.i(TAG, "network $why, no resolvers yet; keeping the previous ones")
                    return
                }
                val applied = runCatching { Mobile.setDNSServers(servers) }.getOrDefault(false)
                Log.i(TAG, "network $why, resolvers now $servers (applied=$applied)")

                // A session established while the device had no network has no
                // DNS server at all, and cannot grow one: addDnsServer is a
                // property of the tunnel, fixed by establish(). Everything
                // above only changes where queries are *forwarded*, so without
                // this the phone loses mesh names for the life of the session
                // — which is what happens after both radios are switched off
                // for long enough that the watchdog restarts the tunnel.
                //
                // Rebuilding is disruptive, so it happens only in the case it
                // repairs: names were never installed, and there is now
                // something to install them with.
                //
                // Both conditions establish() checks, not just the one that
                // changed: if the config cannot yield a resolver address then
                // rebuilding fixes nothing, and every future network event
                // would try again. And once per session, because a rebuild
                // that does not restore names must not become a loop.
                if (MeshState.snapshot.value.names.isEmpty() &&
                    !rebuiltForNames &&
                    Mobile.dnsAddress(filesDir.absolutePath).isNotEmpty()
                ) {
                    rebuiltForNames = true
                    Log.i(TAG, "names were unavailable and a resolver is reachable again; rebuilding")
                    MeshState.log("INFO", "network is back — rebuilding the tunnel to restore mesh names")
                    restart("network back, restoring mesh names")
                }
            }
        }

        runCatching { cm.registerNetworkCallback(request, cb) }
            .onSuccess { netCallback = cb }
            .onFailure { Log.w(TAG, "could not watch networks: ${it.message}") }
    }

    /**
     * Points the VPN at the network currently carrying its traffic.
     *
     * Called on every change and once at connect. Passing null would mean "use
     * the system default", which is also correct but tells the system less; an
     * explicit network is what makes accounting and capability reporting right.
     */
    private fun setUnderlying() {
        val active = underlyingNetwork()
        runCatching { setUnderlyingNetworks(active?.let { arrayOf(it) }) }
            .onFailure { Log.w(TAG, "could not set underlying networks: ${it.message}") }
    }

    /** The network carrying the tunnel's own traffic, or null between networks. */
    private fun underlyingNetwork(): Network? {
        val cm = getSystemService(ConnectivityManager::class.java) ?: return null
        return cm.activeNetwork?.takeIf { net ->
            val caps = cm.getNetworkCapabilities(net)
            caps != null &&
                caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) &&
                caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
        }
    }

    /**
     * This device's addresses on the underlying network, comma-separated, for
     * the core to announce. Empty between networks. Link-local, loopback and
     * multicast addresses are dropped here; the core filters again.
     */
    private fun underlyingAddresses(): String {
        val cm = getSystemService(ConnectivityManager::class.java) ?: return ""
        val net = underlyingNetwork() ?: return ""
        val props = cm.getLinkProperties(net) ?: return ""
        return props.linkAddresses
            .map { it.address }
            .filter {
                !it.isLinkLocalAddress && !it.isLoopbackAddress &&
                    !it.isMulticastAddress && !it.isAnyLocalAddress
            }
            .mapNotNull { it.hostAddress?.substringBefore('%') }
            .joinToString(",")
    }

    private fun unwatchNetworks() {
        val cb = netCallback ?: return
        netCallback = null
        usableNetworks.clear()
        val cm = getSystemService(ConnectivityManager::class.java)
        runCatching { cm?.unregisterNetworkCallback(cb) }
    }

    // --- notification -------------------------------------------------------

    private fun notification(text: String): Notification {
        val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        if (mgr.getNotificationChannel(CHANNEL) == null) {
            mgr.createNotificationChannel(
                NotificationChannel(CHANNEL, "Mesh", NotificationManager.IMPORTANCE_LOW).apply {
                    description = "Shown while the mesh is connected"
                    setShowBadge(false)
                }
            )
        }

        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE
        )
        val disconnect = PendingIntent.getService(
            this, 1, Intent(this, MeshVpnService::class.java).setAction(ACTION_DISCONNECT),
            PendingIntent.FLAG_IMMUTABLE
        )

        return Notification.Builder(this, CHANNEL)
            .setContentTitle("Shrooms")
            .setContentText(text)
            .setSmallIcon(R.drawable.ic_mesh)
            .setContentIntent(open)
            .addAction(Notification.Action.Builder(null, "Disconnect", disconnect).build())
            .setOngoing(true)
            .build()
    }

    private fun notify(text: String) {
        val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        mgr.notify(NOTIFICATION_ID, notification(text))
        // Whatever went wrong is over: leaving "Shrooms stopped" on the shade
        // while it is plainly running is worse than never having said it.
        runCatching { mgr.cancel(GONE_NOTIFICATION_ID) }
    }
}
