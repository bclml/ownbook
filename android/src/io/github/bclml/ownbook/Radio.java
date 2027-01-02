package io.github.bclml.ownbook;

import android.Manifest;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothDevice;
import android.bluetooth.BluetoothGatt;
import android.bluetooth.BluetoothGattCallback;
import android.bluetooth.BluetoothGattCharacteristic;
import android.bluetooth.BluetoothGattDescriptor;
import android.bluetooth.BluetoothGattService;
import android.bluetooth.BluetoothManager;
import android.bluetooth.BluetoothProfile;
import android.content.Context;
import android.content.pm.PackageManager;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.os.Build;
import android.os.PowerManager;
import android.util.Log;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.util.ArrayDeque;
import java.util.UUID;

/**
 * The person's own MeshCore radio, over Bluetooth. Everything about MeshCore is
 * in the Go program; this only passes its frames on. The program connects to a
 * socket in the app's own folder, where no other app can come, and gets one byte
 * once the radio is there. When either side goes, both are closed, and the
 * program connects again.
 */
final class Radio {
    /** What MeshCore's firmware, like many small devices, offers as a serial port. */
    static final UUID SERVICE = UUID.fromString("6e400001-b5a3-f393-e0a9-e50e24dcca9e");
    private static final UUID TO = UUID.fromString("6e400002-b5a3-f393-e0a9-e50e24dcca9e");
    private static final UUID FROM = UUID.fromString("6e400003-b5a3-f393-e0a9-e50e24dcca9e");
    private static final UUID TELL = UUID.fromString("00002902-0000-1000-8000-00805f9b34fb");
    private static final String TAG = "YourBook", PREFS = "radio", ADDRESS = "address";

    private final Context context;
    private final PowerManager.WakeLock moment;
    private LocalSocket name; // must stay, or the server socket closes
    private volatile boolean stopping;

    Radio(Context context) {
        this.context = context;
        moment = context.getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "yourbook:radio");
        moment.setReferenceCounted(false);
    }

    static boolean possible(Context c) {
        return c.getPackageManager().hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE);
    }

    static File socket(Context c) {
        return new File(c.getFilesDir(), "radio");
    }

    static void choose(Context c, String address) {
        c.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString(ADDRESS, address).apply();
    }

    static boolean allowed(Context c) {
        return Build.VERSION.SDK_INT < 31 || c.checkSelfPermission(Manifest.permission.BLUETOOTH_CONNECT) == PackageManager.PERMISSION_GRANTED;
    }

    void start() {
        Thread t = new Thread(this::run, "yourbook-radio");
        t.setDaemon(true);
        t.start();
    }

    void stop() {
        stopping = true;
        try {
            if (name != null) {
                name.close();
            }
        } catch (IOException e) {
            // it is closed
        }
    }

    private void run() {
        File at = socket(context);
        at.delete();
        try {
            name = new LocalSocket();
            name.bind(new LocalSocketAddress(at.getPath(), LocalSocketAddress.Namespace.FILESYSTEM));
            LocalServerSocket server = new LocalServerSocket(name.getFileDescriptor());
            while (!stopping) {
                LocalSocket program = server.accept();
                if (program.getPeerCredentials().getUid() != android.os.Process.myUid()) {
                    program.close();
                    continue;
                }
                new Link(program).serve();
            }
        } catch (IOException e) {
            if (!stopping) {
                Log.w(TAG, "the radio's socket stopped", e);
            }
        }
    }

    /** One connection of the program, and the radio's for as long as it lasts. */
    private final class Link extends BluetoothGattCallback {
        private final LocalSocket program;
        private final ArrayDeque<byte[]> waiting = new ArrayDeque<>();
        private BluetoothGatt gatt;
        private BluetoothGattCharacteristic to;
        private boolean ready, lost, gone, written;

        Link(LocalSocket program) {
            this.program = program;
        }

        void serve() {
            Thread reader = new Thread(this::read, "yourbook-radio-in");
            reader.setDaemon(true);
            reader.start();
            try {
                if (find()) {
                    program.getOutputStream().write('\n');
                    pass();
                }
            } catch (IOException | InterruptedException | RuntimeException e) {
                Log.i(TAG, "the radio's connection ended: " + e);
            } finally {
                letGo();
                try {
                    program.close();
                } catch (IOException e) {
                    // it is closed
                }
            }
        }

        private void read() {
            RadioFrames frames = new RadioFrames();
            byte[] buf = new byte[2048];
            try {
                InputStream in = program.getInputStream();
                for (int n; (n = in.read(buf)) >= 0;) {
                    synchronized (this) {
                        waiting.addAll(frames.add(buf, n));
                        notifyAll();
                    }
                }
            } catch (IOException e) {
                // the same as its end
            }
            synchronized (this) {
                gone = true;
                notifyAll();
            }
        }

        /** Waits for the chosen radio, however long that takes. After the first try, Android itself watches for it, which needs little power. */
        private boolean find() throws InterruptedException {
            for (boolean patient = false; ; ) {
                BluetoothDevice device = device();
                if (device == null) {
                    if (rest(3000)) {
                        return false;
                    }
                    continue;
                }
                synchronized (this) {
                    ready = lost = false;
                    gatt = device.connectGatt(context, patient, this, BluetoothDevice.TRANSPORT_LE);
                    long until = System.nanoTime() + 30_000_000_000L;
                    while (gatt != null && !ready && !lost && !gone && (patient || System.nanoTime() < until)) {
                        wait(5000);
                        if (!device.equals(device())) { // another was chosen, or Bluetooth is off
                            lost = true;
                        }
                    }
                    if (ready && !lost && !gone) {
                        return true;
                    }
                }
                letGo();
                patient = true;
                if (rest(3000)) {
                    return false;
                }
            }
        }

        private synchronized boolean rest(long ms) throws InterruptedException {
            if (!gone) {
                wait(ms);
            }
            return gone;
        }

        /** The chosen radio, if it is paired and Bluetooth is on. */
        private BluetoothDevice device() {
            String address = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(ADDRESS, "");
            BluetoothAdapter bluetooth = context.getSystemService(BluetoothManager.class).getAdapter();
            if (address.isEmpty() || bluetooth == null || !allowed(context) || !bluetooth.isEnabled()) {
                return null;
            }
            BluetoothDevice device = bluetooth.getRemoteDevice(address);
            return device.getBondState() == BluetoothDevice.BOND_BONDED ? device : null;
        }

        /** Gives the radio one frame at a time. */
        private synchronized void pass() throws InterruptedException {
            while (!lost && !gone) {
                byte[] next = waiting.poll();
                if (next == null) {
                    wait();
                    continue;
                }
                written = false;
                to.setWriteType(BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT);
                to.setValue(next);
                long until = System.nanoTime() + 10_000_000_000L;
                boolean sent = gatt.writeCharacteristic(to);
                while (sent && !written && !lost && !gone && System.nanoTime() < until) {
                    wait(1000);
                }
                if (!sent || !written) {
                    return;
                }
            }
        }

        private synchronized void letGo() {
            if (gatt != null) {
                gatt.disconnect();
                gatt.close();
                gatt = null;
            }
        }

        private synchronized void end(BluetoothGatt g) {
            if (g == gatt || gatt == null) { // and not one from before
                lost = true;
                notifyAll();
            }
        }

        @Override
        public void onConnectionStateChange(BluetoothGatt g, int status, int state) {
            if (state == BluetoothProfile.STATE_CONNECTED && status == BluetoothGatt.GATT_SUCCESS) {
                if (!g.requestMtu(517) && !g.discoverServices()) { // whole packets in one piece
                    end(g);
                }
            } else if (state == BluetoothProfile.STATE_DISCONNECTED) {
                end(g);
            }
        }

        @Override
        public void onMtuChanged(BluetoothGatt g, int mtu, int status) {
            if (to == null && !g.discoverServices()) {
                end(g);
            }
        }

        @Override
        public void onServicesDiscovered(BluetoothGatt g, int status) {
            BluetoothGattService service = g.getService(SERVICE);
            BluetoothGattCharacteristic from = service == null ? null : service.getCharacteristic(FROM);
            BluetoothGattDescriptor tell = from == null ? null : from.getDescriptor(TELL);
            synchronized (this) {
                to = service == null ? null : service.getCharacteristic(TO);
            }
            if (to == null || tell == null || !g.setCharacteristicNotification(from, true)) {
                end(g);
                return;
            }
            tell.setValue(BluetoothGattDescriptor.ENABLE_NOTIFICATION_VALUE);
            if (!g.writeDescriptor(tell)) {
                end(g);
            }
        }

        @Override
        public void onDescriptorWrite(BluetoothGatt g, BluetoothGattDescriptor d, int status) {
            if (status != BluetoothGatt.GATT_SUCCESS) {
                end(g);
                return;
            }
            synchronized (this) {
                ready = true;
                notifyAll();
            }
        }

        @Override
        public void onCharacteristicWrite(BluetoothGatt g, BluetoothGattCharacteristic c, int status) {
            if (status != BluetoothGatt.GATT_SUCCESS) {
                end(g);
                return;
            }
            synchronized (this) {
                written = true;
                notifyAll();
            }
        }

        @Override
        public void onCharacteristicChanged(BluetoothGatt g, BluetoothGattCharacteristic c) {
            byte[] body = c.getValue();
            if (body == null || body.length == 0) {
                return;
            }
            moment.acquire(3000); // so that the program can read it while the phone sleeps
            try {
                program.getOutputStream().write(RadioFrames.wrap(body));
            } catch (IOException e) {
                end(g);
            }
        }
    }
}
