"use strict";
// Runs beside the page, and hands over what the microphone hears in pieces of
// 20 milliseconds.
class Mic extends AudioWorkletProcessor {
  constructor() {
    super();
    this.size = sampleRate / 50;
    this.held = new Float32Array(this.size);
    this.at = 0;
  }
  process([[input]]) {
    for (const sample of input ?? []) {
      this.held[this.at++] = sample;
      if (this.at === this.size) {
        this.port.postMessage(this.held.slice());
        this.at = 0;
      }
    }
    return true;
  }
}
registerProcessor("mic", Mic);
