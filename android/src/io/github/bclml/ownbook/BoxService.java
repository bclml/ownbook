package io.github.bclml.ownbook;

import android.Manifest;
import android.app.AlarmManager;
import android.app.Notification;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.os.BatteryManager;
import android.os.Build;
import android.os.Environment;
import android.os.IBinder;
import android.os.PowerManager;
import android.os.SystemClock;
import android.util.Log;
import android.webkit.CookieManager;
import java.io.File;
import java.io.IOException;
import java.net.HttpURLConnection;
import java.net.InetAddress;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.StandardCopyOption;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;
import org.json.JSONArray;
import org.json.JSONObject;

/** Runs the YourBook program, tells it about the network, and shows what is new. */
public class BoxService extends Service {
    private static final String TAG = "YourBook";
    static final int NOTE_RUNNING = 1, NOTE_MESSAGES = 2, NOTE_CALL = 3, NOTE_RADIO = 4;
    private static final long LOOK_EVERY = 8_000, WAKE_EVERY = 10 * 60_000;

    static final String TALK = "io.github.bclml.ownbook.TALK";

    private volatile boolean stopping;
    private volatile Process program;
    private PowerManager.WakeLock awake, moment;
    private Thread runner, looker;
    private Radio radio;
    private ConnectivityManager networks;
    private final Object lookNow = new Object();
    private final Set<String> ringing = new HashSet<>();

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @Override
    public void onCreate() {
        super.onCreate();
        stayOn(false);
        App.home(this).mkdirs();
        PowerManager power = getSystemService(PowerManager.class);
        awake = power.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "yourbook:charging");
        awake.setReferenceCounted(false);
        moment = power.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "yourbook:look");
        moment.setReferenceCounted(false);

        networks = getSystemService(ConnectivityManager.class);
        writeNetwork(networks.getLinkProperties(networks.getActiveNetwork()));
        networks.registerDefaultNetworkCallback(onNetwork);

        // While charging the phone stays awake, so a long backup can finish.
        IntentFilter charging = new IntentFilter(Intent.ACTION_POWER_CONNECTED);
        charging.addAction(Intent.ACTION_POWER_DISCONNECTED);
        registerReceiver(onPower, charging);
        keepAwake(getSystemService(BatteryManager.class).isCharging());

        if (Radio.possible(this)) {
            radio = new Radio(this);
            radio.start();
        }
        runner = new Thread(this::run, "yourbook");
        runner.start();
        looker = new Thread(this::look, "yourbook-news");
        looker.start();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int id) {
        if (intent != null && TALK.equals(intent.getAction())) {
            stayOn(intent.getBooleanExtra("on", false));
            return START_STICKY;
        }
        if (intent != null && Wake.LOOK.equals(intent.getAction())) {
            moment.acquire(20_000);
        }
        synchronized (lookNow) {
            lookNow.notifyAll();
        }
        // When the phone sleeps, this wakes it now and then.
        PendingIntent again = PendingIntent.getForegroundService(this, 0, new Intent(this, BoxService.class).setAction(Wake.LOOK),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        getSystemService(AlarmManager.class).setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, SystemClock.elapsedRealtime() + WAKE_EVERY, again);
        return START_STICKY;
    }

    @Override
    public void onDestroy() {
        stopping = true;
        Process p = program;
        if (p != null) {
            p.destroy();
        }
        if (radio != null) {
            radio.stop();
        }
        runner.interrupt();
        looker.interrupt();
        networks.unregisterNetworkCallback(onNetwork);
        unregisterReceiver(onPower);
        keepAwake(false);
        super.onDestroy();
    }

    /** Keeps this service in front. Talking also needs the microphone while the screen is off. */
    private void stayOn(boolean talking) {
        Notification note = new Notification.Builder(this, App.RUNNING).setSmallIcon(R.drawable.note)
                .setContentTitle(talking ? "You are in a call" : "YourBook is running")
                .setContentText(talking ? "Tap to go back to it." : "It backs up this phone and watches for messages.")
                .setContentIntent(open(talking ? "chat" : "")).setOngoing(true).build();
        int why = Build.VERSION.SDK_INT >= 34 ? ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE : 0;
        boolean mic = checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED;
        if (talking && mic) {
            why |= ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE;
        }
        if (why != 0) {
            startForeground(NOTE_RUNNING, note, why);
        } else {
            startForeground(NOTE_RUNNING, note);
        }
    }

    private void keepAwake(boolean on) {
        if (on) {
            awake.acquire();
        } else if (awake.isHeld()) {
            awake.release();
        }
    }

    private final BroadcastReceiver onPower = new BroadcastReceiver() {
        @Override
        public void onReceive(Context context, Intent intent) {
            keepAwake(Intent.ACTION_POWER_CONNECTED.equals(intent.getAction()));
        }
    };

    private final ConnectivityManager.NetworkCallback onNetwork = new ConnectivityManager.NetworkCallback() {
        @Override
        public void onLinkPropertiesChanged(Network network, LinkProperties link) {
            writeNetwork(link);
        }

        @Override
        public void onCapabilitiesChanged(Network network, NetworkCapabilities can) {
            writeNetwork(networks.getLinkProperties(network));
        }

        @Override
        public void onLost(Network network) {
            writeNetwork(null);
        }
    };

    private File networkFile() {
        return new File(getFilesDir(), "network");
    }

    /** See src/netinfo/addresses_android.go for why the program needs this. */
    private synchronized void writeNetwork(LinkProperties link) {
        StringBuilder out = new StringBuilder();
        if (link != null) {
            for (LinkAddress a : link.getLinkAddresses()) {
                out.append("address ").append(plain(a.getAddress())).append('/').append(a.getPrefixLength()).append('\n');
            }
            for (InetAddress a : link.getDnsServers()) {
                out.append("dns ").append(plain(a)).append('\n');
            }
        }
        NetworkCapabilities can = networks.getNetworkCapabilities(networks.getActiveNetwork());
        if (can != null && !can.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)) {
            out.append("metered yes\n");
        }
        if (can != null && can.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) {
            out.append("vpn yes\n");
        }
        try {
            File next = new File(getFilesDir(), "network.new");
            Files.write(next.toPath(), out.toString().getBytes(StandardCharsets.UTF_8));
            Files.move(next.toPath(), networkFile().toPath(), StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
        } catch (IOException e) {
            Log.w(TAG, "could not note the network", e);
        }
    }

    private static String plain(InetAddress a) {
        String s = a.getHostAddress();
        int zone = s.indexOf('%');
        return zone < 0 ? s : s.substring(0, zone);
    }

    /** Keeps the program running until this service stops. */
    private void run() {
        long wait = 1000;
        while (!stopping) {
            long started = SystemClock.elapsedRealtime();
            try {
                File log = new File(getFilesDir(), "yourbook.log");
                new File(App.home(this), "page-address").delete(); // its key is old
                ProcessBuilder b = new ProcessBuilder(getApplicationInfo().nativeLibraryDir + "/libyourbook.so", "run",
                        "-with-parent", "-no-browser", "-no-tor", "-home", App.home(this).getPath(), "-web", App.WEB);
                Map<String, String> env = b.environment();
                File room = getExternalFilesDir(null);
                env.put("HOME", getFilesDir().getPath());
                env.put("TMPDIR", getCacheDir().getPath());
                env.put("YOURBOOK_SHARED", Environment.getExternalStorageDirectory().getPath());
                env.put("YOURBOOK_ROOM", (room == null ? getFilesDir() : room).getPath());
                env.put("YOURBOOK_NETWORK", networkFile().getPath());
                env.put("YOURBOOK_NAME", Build.MODEL);
                if (radio != null) {
                    env.put("YOURBOOK_RADIO", Radio.socket(this).getPath());
                }
                b.redirectErrorStream(true).redirectOutput(log); // starts over each time
                program = b.start();
                int code = program.waitFor();
                Log.w(TAG, "the program stopped with code " + code);
            } catch (IOException e) {
                Log.e(TAG, "the program did not start", e);
            } catch (InterruptedException e) {
                return;
            }
            wait = SystemClock.elapsedRealtime() - started > 60_000 ? 1000 : Math.min(wait * 2, 60_000);
            SystemClock.sleep(stopping ? 0 : wait);
        }
    }

    /** Asks the program what is new, and shows that outside the app. */
    private void look() {
        while (!stopping) {
            try {
                String cookies = CookieManager.getInstance().getCookie(App.ORIGIN);
                if (cookies != null && !cookies.isEmpty()) {
                    lookAtRadio(cookies); // first, as it also works while the box is away
                    long after = getSharedPreferences("news", MODE_PRIVATE).getLong("after", 0);
                    JSONObject news = ask("/api/news?after=" + after, cookies);
                    if (news != null) {
                        show(news, after);
                    }
                }
            } catch (Exception e) {
                Log.d(TAG, "no news: " + e); // it is starting, or the box is away
            }
            synchronized (lookNow) {
                try {
                    lookNow.wait(LOOK_EVERY);
                } catch (InterruptedException e) {
                    return;
                }
            }
        }
    }

    /** What came over the phone's own radio. */
    private void lookAtRadio(String cookies) throws Exception {
        long after = getSharedPreferences("news", MODE_PRIVATE).getLong("radio", 0);
        JSONObject news = radio == null ? null : ask("/api/pocket-news?after=" + after, cookies);
        if (news == null || news.optInt("messages") == 0) {
            return;
        }
        getSharedPreferences("news", MODE_PRIVATE).edit().putLong("radio", news.optLong("latest")).apply();
        if (!MainActivity.visible) {
            getSystemService(NotificationManager.class).notify(NOTE_RADIO, new Notification.Builder(this, App.MESSAGES).setSmallIcon(R.drawable.note)
                    .setContentTitle("New radio message").setContentText("From " + news.optString("from")).setContentIntent(open("radio")).setAutoCancel(true).build());
        }
    }

    static JSONObject ask(String path, String cookies) throws Exception {
        HttpURLConnection c = (HttpURLConnection) new URL(App.ORIGIN + path).openConnection();
        try {
            c.setConnectTimeout(3000);
            c.setReadTimeout(40_000);
            c.setRequestProperty("Cookie", cookies);
            if (c.getResponseCode() != 200) {
                return null;
            }
            return new JSONObject(new String(c.getInputStream().readAllBytes(), StandardCharsets.UTF_8));
        } finally {
            c.disconnect();
        }
    }

    private void show(JSONObject news, long after) throws Exception {
        NotificationManager notes = getSystemService(NotificationManager.class);
        long latest = news.optLong("latest");
        int messages = news.optInt("messages");
        if (latest > after) {
            getSharedPreferences("news", MODE_PRIVATE).edit().putLong("after", latest).apply();
        }
        // The first look after installing only notes where to start.
        if (messages > 0 && after > 0 && !MainActivity.visible) {
            notes.notify(NOTE_MESSAGES, new Notification.Builder(this, App.MESSAGES).setSmallIcon(R.drawable.note)
                    .setContentTitle(messages == 1 ? "New message" : messages + " new messages").setContentText("From " + news.optString("from"))
                    .setContentIntent(open("chat")).setAutoCancel(true).build());
        }
        JSONArray calls = news.getJSONArray("calls");
        Set<String> now = new HashSet<>();
        for (int i = 0; i < calls.length(); i++) {
            JSONObject call = calls.getJSONObject(i);
            String room = call.getString("room");
            now.add(room);
            if (ringing.contains(room) || MainActivity.visible) {
                continue;
            }
            Notification ring = new Notification.Builder(this, App.CALLS).setSmallIcon(R.drawable.note)
                    .setContentTitle(call.getString("name") + " is calling").setContentText("Tap to answer")
                    .setCategory(Notification.CATEGORY_CALL).setContentIntent(ring(call)).setFullScreenIntent(ring(call), true)
                    .setVisibility(Notification.VISIBILITY_PUBLIC).setAutoCancel(true).build();
            ring.flags |= Notification.FLAG_INSISTENT; // rings until it is answered or over
            notes.notify(NOTE_CALL, ring);
        }
        if (now.isEmpty() && !ringing.isEmpty() || MainActivity.visible) {
            notes.cancel(NOTE_CALL);
            CallActivity.over();
        }
        ringing.clear();
        ringing.addAll(now);
    }

    /** The ringing screen, which also shows while the phone is locked. */
    private PendingIntent ring(JSONObject call) {
        Intent intent = new Intent(this, CallActivity.class).putExtra("name", call.optString("name")).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        return PendingIntent.getActivity(this, 1, intent, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    }

    private PendingIntent open(String room) {
        Intent intent = new Intent(this, MainActivity.class).putExtra("room", room).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP);
        return PendingIntent.getActivity(this, room.hashCode(), intent, PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    }
}
