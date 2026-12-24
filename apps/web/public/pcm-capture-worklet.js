class PcmCaptureProcessor extends AudioWorkletProcessor {
  constructor() {
    super();
    this._chunkSize = 2048;
    this._buffer = new Float32Array(this._chunkSize);
    this._offset = 0;
  }

  process(inputs) {
    const input = inputs[0];
    if (!input || !input[0]) return true;
    const channel = input[0];
    let cursor = 0;
    while (cursor < channel.length) {
      const copyLen = Math.min(this._chunkSize - this._offset, channel.length - cursor);
      this._buffer.set(channel.subarray(cursor, cursor + copyLen), this._offset);
      this._offset += copyLen;
      cursor += copyLen;
      if (this._offset >= this._chunkSize) {
        const out = this._buffer;
        this.port.postMessage(out, [out.buffer]);
        this._buffer = new Float32Array(this._chunkSize);
        this._offset = 0;
      }
    }
    return true;
  }
}

registerProcessor('lecture-lens-pcm-capture', PcmCaptureProcessor);
