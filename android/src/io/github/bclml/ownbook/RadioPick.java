package io.github.bclml.ownbook;

import android.Manifest;
import android.app.Activity;
import android.bluetooth.BluetoothAdapter;
import android.bluetooth.BluetoothDevice;
import android.bluetooth.BluetoothManager;
import android.bluetooth.le.ScanFilter;
import android.bluetooth.le.ScanResult;
import android.companion.AssociationRequest;
import android.companion.BluetoothLeDeviceFilter;
import android.companion.CompanionDeviceManager;
import android.content.Intent;
import android.content.IntentSender;
import android.content.pm.PackageManager;
import android.os.ParcelUuid;
import java.util.function.Consumer;

/**
 * Choosing the radio that Radio then uses. Android shows the list itself, so
 * YourBook never needs to see what other devices are nearby.
 */
final class RadioPick {
    static final int ALLOW = 51, SWITCH = 52, CHOOSE = 53;
    private final Activity activity;
    private final Consumer<String> say;
    private final Consumer<Boolean> done;

    RadioPick(Activity activity, Consumer<String> say, Consumer<Boolean> done) {
        this.activity = activity;
        this.say = say;
        this.done = done;
    }

    void start() {
        BluetoothAdapter bluetooth = activity.getSystemService(BluetoothManager.class).getAdapter();
        CompanionDeviceManager list = activity.getSystemService(CompanionDeviceManager.class);
        if (bluetooth == null || list == null) {
            stop("This phone can't connect to a radio.");
        } else if (!Radio.allowed(activity)) {
            activity.requestPermissions(new String[] {Manifest.permission.BLUETOOTH_CONNECT}, ALLOW);
        } else if (!bluetooth.isEnabled()) {
            activity.startActivityForResult(new Intent(BluetoothAdapter.ACTION_REQUEST_ENABLE), SWITCH);
        } else {
            say.accept("Looking for your radio. Close MeshCore's own app first.");
            ScanFilter radios = new ScanFilter.Builder().setServiceUuid(new ParcelUuid(Radio.SERVICE)).build();
            list.associate(new AssociationRequest.Builder().addDeviceFilter(new BluetoothLeDeviceFilter.Builder().setScanFilter(radios).build()).build(),
                    new CompanionDeviceManager.Callback() {
                        @Override
                        public void onDeviceFound(IntentSender chooser) {
                            try {
                                activity.startIntentSenderForResult(chooser, CHOOSE, null, 0, 0, 0);
                            } catch (IntentSender.SendIntentException e) {
                                stop("The list of radios did not open.");
                            }
                        }

                        @Override
                        public void onFailure(CharSequence why) {
                            stop("No radio found. Check that it is on and close by.");
                        }
                    }, null);
        }
    }

    void allowed(int[] answers) {
        if (answers.length > 0 && answers[0] == PackageManager.PERMISSION_GRANTED) {
            start();
        } else {
            stop("Without that permission YourBook can't use your radio.");
        }
    }

    void answered(int code, int result, Intent data) {
        if (result != Activity.RESULT_OK) {
            done.accept(false);
        } else if (code == SWITCH) {
            start();
        } else {
            ScanResult found = data == null ? null : data.getParcelableExtra(CompanionDeviceManager.EXTRA_DEVICE);
            if (found == null) {
                stop("That didn't work. Try again.");
                return;
            }
            BluetoothDevice radio = found.getDevice();
            Radio.choose(activity, radio.getAddress());
            if (radio.getBondState() != BluetoothDevice.BOND_BONDED) {
                say.accept("Type the code from your radio's screen. No screen? Try 123456.");
                radio.createBond(); // Android asks for the code, and Radio waits until that is done
            }
            done.accept(true);
        }
    }

    private void stop(String why) {
        say.accept(why);
        done.accept(false);
    }
}
