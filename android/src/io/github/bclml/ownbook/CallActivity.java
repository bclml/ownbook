package io.github.bclml.ownbook;

import android.app.Activity;
import android.app.KeyguardManager;
import android.app.NotificationManager;
import android.content.Intent;
import android.os.Bundle;
import android.view.Gravity;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/**
 * Rings over the lock screen. It only shows who is calling: to answer, the
 * phone must be unlocked, so nobody else can look into YourBook this way.
 */
public class CallActivity extends Activity {
    private static CallActivity shown;

    @Override
    protected void onCreate(Bundle saved) {
        super.onCreate(saved);
        shown = this;
        setShowWhenLocked(true);
        setTurnScreenOn(true);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        LinearLayout all = new LinearLayout(this);
        all.setOrientation(LinearLayout.VERTICAL);
        all.setGravity(Gravity.CENTER);
        all.setPadding(64, 64, 64, 64);
        TextView who = new TextView(this);
        who.setText(getIntent().getStringExtra("name") + " is calling");
        who.setTextSize(30);
        who.setGravity(Gravity.CENTER);
        who.setPadding(0, 0, 0, 96);
        all.addView(who);
        Button answer = new Button(this);
        answer.setText("Answer");
        answer.setTextSize(22);
        answer.setOnClickListener(v -> answer());
        all.addView(answer);
        Button quiet = new Button(this);
        quiet.setText("Stop ringing");
        quiet.setTextSize(22);
        quiet.setOnClickListener(v -> stop());
        all.addView(quiet);
        setContentView(all);
    }

    private void answer() {
        KeyguardManager lock = getSystemService(KeyguardManager.class);
        if (!lock.isKeyguardLocked()) {
            open();
            return;
        }
        lock.requestDismissKeyguard(this, new KeyguardManager.KeyguardDismissCallback() {
            @Override
            public void onDismissSucceeded() {
                open();
            }
        });
    }

    private void open() {
        startActivity(new Intent(this, MainActivity.class).putExtra("room", "chat").addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP));
        stop();
    }

    private void stop() {
        getSystemService(NotificationManager.class).cancel(BoxService.NOTE_CALL);
        finish();
    }

    /** The caller gave up, or it was answered elsewhere. */
    static void over() {
        CallActivity a = shown;
        if (a != null) {
            a.runOnUiThread(a::finish);
        }
    }

    @Override
    protected void onDestroy() {
        if (shown == this) {
            shown = null;
        }
        super.onDestroy();
    }
}
