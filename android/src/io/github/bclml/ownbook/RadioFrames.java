package io.github.bclml.ownbook;

import java.io.ByteArrayOutputStream;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;

/**
 * Over a USB cable, MeshCore's frames start with a letter and their length. Over
 * Bluetooth each message is one frame, without those. The program speaks the
 * first, so this turns one into the other. See src/meshcore/companion.go.
 */
final class RadioFrames {
    private static final int LONGEST = 176;
    private byte[] have = new byte[0];

    /** Finds the frames in what the program wrote. It also asks in the languages of other radios, which is skipped. */
    List<byte[]> add(byte[] data, int n) {
        ByteArrayOutputStream all = new ByteArrayOutputStream();
        all.write(have, 0, have.length);
        all.write(data, 0, n);
        byte[] b = all.toByteArray();
        List<byte[]> out = new ArrayList<>();
        int at = 0;
        while (at < b.length) {
            if (b[at] != '<') {
                at++;
                continue;
            }
            if (b.length - at < 3) {
                break;
            }
            int size = (b[at + 1] & 255) | (b[at + 2] & 255) << 8;
            if (size == 0 || size > LONGEST) {
                at++;
                continue;
            }
            if (b.length - at < 3 + size) {
                break;
            }
            out.add(Arrays.copyOfRange(b, at + 3, at + 3 + size));
            at += 3 + size;
        }
        have = Arrays.copyOfRange(b, at, b.length);
        return out;
    }

    /** The same the other way, for what the radio said. */
    static byte[] wrap(byte[] body) {
        byte[] out = new byte[body.length + 3];
        out[0] = '>';
        out[1] = (byte) body.length;
        out[2] = (byte) (body.length >> 8);
        System.arraycopy(body, 0, out, 3, body.length);
        return out;
    }
}
