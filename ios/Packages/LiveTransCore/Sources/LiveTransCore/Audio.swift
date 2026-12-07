import Foundation

/// 与安卓端一致的采集格式：16 kHz、单声道、PCM16 小端，每包 1280 个采样（2560 字节 / 80 ms）。
public enum AudioFormat {
    public static let sampleRate = 16_000
    public static let samplesPerPacket = 1_280
    public static let bytesPerPacket = samplesPerPacket * 2
}

/// 把任意长度的采样块攒成固定 80 ms 的包。
public struct PCMPacketizer: Sendable {
    private var pending: [Int16] = []

    public init() {}

    /// 追加采样，返回已经凑满的包（可能为 0 个或多个）。
    public mutating func append(_ samples: [Int16]) -> [Data] {
        pending.append(contentsOf: samples)
        var packets: [Data] = []
        while pending.count >= AudioFormat.samplesPerPacket {
            let chunk = pending.prefix(AudioFormat.samplesPerPacket)
            packets.append(Self.encode(Array(chunk)))
            pending.removeFirst(AudioFormat.samplesPerPacket)
        }
        return packets
    }

    /// 停止收音时把不满一包的尾巴补零发出，避免丢掉最后几个字。
    public mutating func flush() -> Data? {
        guard !pending.isEmpty else { return nil }
        var tail = pending
        tail.append(contentsOf: repeatElement(0, count: AudioFormat.samplesPerPacket - tail.count))
        pending.removeAll()
        return Self.encode(tail)
    }

    public static func encode(_ samples: [Int16]) -> Data {
        var data = Data(capacity: samples.count * 2)
        for sample in samples {
            var little = sample.littleEndian
            withUnsafeBytes(of: &little) { data.append(contentsOf: $0) }
        }
        return data
    }

    public static func decode(_ data: Data) -> [Int16] {
        stride(from: 0, to: data.count - 1, by: 2).map { index in
            Int16(littleEndian: Int16(bitPattern: UInt16(data[data.startIndex + index]) | UInt16(data[data.startIndex + index + 1]) << 8))
        }
    }
}
