#!/usr/bin/env python3
"""最小 SNMP v2c agent 模拟器：模拟一台 8 口交换机，用于冒烟测试。

- 标准库实现 BER 编解码，无第三方依赖。
- 支持 Get / GetNext / GetBulk。
- ifHCInOctets / ifHCOutOctets 按接口速率持续增长，模拟真实流量；
  错误/丢弃计数器缓慢递增；sysUpTime 随时间推进。
"""
import random
import signal
import socket
import sys
import threading
import time
import traceback

LISTEN_PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 1161
COMMUNITY = "public"
IF_COUNT = 8
START_TIME = time.time()

# 每接口速率（bit/s）：前 4 口高流量，后 4 口低/无流量。
IF_SPEED_BPS = [10_000_000_000, 10_000_000_000, 1_000_000_000, 1_000_000_000,
                1_000_000_000, 1_000_000_000, 100_000_000, 100_000_000]
IF_LOAD = [0.55, 0.42, 0.31, 0.18, 0.08, 0.03, 0.0, 0.0]
IF_OPER_STATUS = [1, 1, 1, 1, 1, 2, 1, 2]  # 6、8 号口 down

# 动态计数器基准值（启动时随机），每 tick 增长。
_counter_lock = threading.Lock()
_counters = {
    (1, i): random.randint(10**9, 2 * 10**9) for i in range(1, IF_COUNT + 1)  # in octets
}
_counters.update({
    (2, i): random.randint(10**9, 2 * 10**9) for i in range(1, IF_COUNT + 1)  # out octets
})
_errors = {i: 0 for i in range(1, IF_COUNT + 1)}
_discards = {i: 0 for i in range(1, IF_COUNT + 1)}

TICK = 0.5


def counter_tick():
    """周期推进动态计数器，模拟真实设备行为。"""
    while True:
        time.sleep(TICK)
        with _counter_lock:
            for i in range(1, IF_COUNT + 1):
                bps = int(IF_SPEED_BPS[i - 1] * IF_LOAD[i - 1] / 8)
                jitter = random.uniform(0.6, 1.4)
                _counters[(1, i)] = (_counters[(1, i)] + int(bps * TICK * jitter)) % 2**64
                _counters[(2, i)] = (_counters[(2, i)] + int(bps * TICK * jitter * 0.8)) % 2**64
                if random.random() < 0.02:
                    _errors[i] += 1
                if random.random() < 0.01:
                    _discards[i] += 1


# ---------------------------------------------------------------------------
# BER 编码
# ---------------------------------------------------------------------------

def ber_len(n):
    if n < 0x80:
        return bytes([n])
    out = b""
    while n:
        out = bytes([n & 0x7F]) + out
        n >>= 7
    return bytes([0x80 | len(out)]) + out


def ber_tlv(tag, payload):
    return bytes([tag]) + ber_len(len(payload)) + payload


def ber_int(v, tag=0x02):
    v = int(v)
    if v == 0:
        return ber_tlv(tag, b"\x00")
    negative = v < 0
    out = b""
    x = v
    while x:
        out = bytes([x & 0xFF]) + out
        x >>= 8
    # 补符号位：正数最高位为 1 时补 0x00，负数补 0xFF 由补码裁剪保证。
    if not negative and out[0] & 0x80:
        out = b"\x00" + out
    return ber_tlv(tag, out)


def ber_octets(data):
    if isinstance(data, str):
        data = data.encode()
    return ber_tlv(0x04, data)


def ber_oid_payload(parts):
    """编码 OID 内容（不含 TLV 头）：首两段合并，其余 base128。"""
    body = bytes([parts[0] * 40 + parts[1]])
    for p in parts[2:]:
        chunk = bytes([p & 0x7F])
        p >>= 7
        while p:
            chunk = bytes([(p & 0x7F) | 0x80]) + chunk
            p >>= 7
        body += chunk
    return body


def ber_oid(text):
    parts = [int(p) for p in text.strip(".").split(".")]
    return ber_tlv(0x06, ber_oid_payload(parts))


TAG_INTEGER = 0x02
TAG_GAUGE = 0x42
TAG_TIMETICKS = 0x43
TAG_COUNTER32 = 0x41
TAG_COUNTER64 = 0x46
TAG_ENDOFMIBVIEW = 0x82


# ---------------------------------------------------------------------------
# BER 解码（仅需支持请求结构）
# ---------------------------------------------------------------------------

def parse_tlv(data, pos):
    tag = data[pos]
    pos += 1
    length = data[pos]
    pos += 1
    if length & 0x80:
        n = length & 0x7F
        length = int.from_bytes(data[pos:pos + n], "big")
        pos += n
    return tag, data[pos:pos + length], pos + length


def decode_oid(raw):
    if not raw:
        return ""
    first = raw[0]
    parts = [first // 40, first % 40]
    val = 0
    for byte in raw[1:]:
        val = (val << 7) | (byte & 0x7F)
        if not byte & 0x80:
            parts.append(val)
            val = 0
    return ".".join(str(p) for p in parts)


def decode_request(data):
    """解析 Get/GetNext/GetBulk 请求，返回 (community, request_id, pdu_type, [oid,...], max_repetitions)。"""
    _, body, _ = parse_tlv(data, 0)            # SEQUENCE
    _, version, pos = parse_tlv(body, 0)       # INTEGER
    _, community, pos = parse_tlv(body, pos)   # OCTET STRING
    pdu_tag, pdu_body, _ = parse_tlv(body, pos)

    _, req_id, p = parse_tlv(pdu_body, 0)
    _, _err, p = parse_tlv(pdu_body, p)
    _, _idx, p = parse_tlv(pdu_body, p)
    _, varbinds, p = parse_tlv(pdu_body, p)

    req_id = int.from_bytes(req_id, "big", signed=True)
    oids = []
    max_rep = 10
    vp = 0
    if pdu_tag == 0xA5:  # GetBulk: err status 位是 non-repeaters，err index 位是 max-repetitions
        _, nr, p2 = parse_tlv(pdu_body, 0)
        _, mr, _ = parse_tlv(pdu_body, p2)
        max_rep = max(1, int.from_bytes(mr, "big"))
    while vp < len(varbinds):
        _, vb, vp = parse_tlv(varbinds, vp)
        _, oid_raw, _ = parse_tlv(vb, 0)
        oids.append(decode_oid(oid_raw))
    return community.decode(), req_id, pdu_tag, oids, max_rep


# ---------------------------------------------------------------------------
# OID 树与响应
# ---------------------------------------------------------------------------

def oid_key(text):
    return tuple(int(p) for p in text.strip(".").split("."))


def build_tree():
    """构建静态 OID → (tag, 编码值) 映射；动态值在查询时计算。"""
    tree = {}

    def put(oid, tag, value):
        if isinstance(value, str):
            value = value.encode()
        elif isinstance(value, int):
            value = value.to_bytes((value.bit_length() + 7) // 8 or 1, "big", signed=False)
        elif isinstance(value, tuple):  # 已编码的 OID 载荷
            value = bytes(value)
        tree[oid_key(oid)] = (tag, value)

    sys_prefix = "1.3.6.1.2.1.1"
    put(f"{sys_prefix}.1.0", 0x04, b"snmpsim virtual switch v1.0")                       # sysDescr
    put(f"{sys_prefix}.2.0", 0x06, ber_oid_payload([1, 3, 6, 1, 4, 1, 9999]))            # sysObjectID
    put(f"{sys_prefix}.4.0", 0x04, b"ops@example.com")                   # sysContact
    put(f"{sys_prefix}.5.0", 0x04, b"sim-sw-01")                         # sysName
    put(f"{sys_prefix}.6.0", 0x04, b"lab-rack-2")                        # sysLocation

    ifx = "1.3.6.1.2.1.2.2.1"   # ifTable 列
    ifxc = "1.3.6.1.2.1.31.1.1.1"  # ifXTable 列
    for i in range(1, IF_COUNT + 1):
        put(f"{ifx}.1.{i}", TAG_INTEGER, i)                                        # ifIndex
        put(f"{ifx}.2.{i}", 0x04, f"GigabitEthernet0/{i}")                         # ifDescr
        put(f"{ifx}.3.{i}", TAG_INTEGER, 6)                                        # ifType ethernetCsmacd
        put(f"{ifx}.5.{i}", TAG_GAUGE, IF_SPEED_BPS[i - 1])                        # ifSpeed
        put(f"{ifx}.7.{i}", TAG_INTEGER, 1)                                        # ifAdminStatus up
        put(f"{ifx}.8.{i}", TAG_INTEGER, IF_OPER_STATUS[i - 1])                    # ifOperStatus
        put(f"{ifx}.11.{i}", TAG_COUNTER32, 1000 + i)                              # ifInUcastPkts
        put(f"{ifx}.13.{i}", TAG_COUNTER32, 5 + i)                                 # ifInDiscards
        put(f"{ifx}.14.{i}", TAG_COUNTER32, 2 + i)                                 # ifInErrors
        put(f"{ifx}.17.{i}", TAG_COUNTER32, 900 + i)                               # ifOutUcastPkts
        put(f"{ifx}.19.{i}", TAG_COUNTER32, 3 + i)                                 # ifOutDiscards
        put(f"{ifx}.20.{i}", TAG_COUNTER32, 1 + i)                                 # ifOutErrors
        put(f"{ifxc}.1.{i}", 0x04, f"Gi0/{i}")                                     # ifName
        put(f"{ifxc}.15.{i}", TAG_GAUGE, IF_SPEED_BPS[i - 1] // 1_000_000)         # ifHighSpeed (Mbps)
        put(f"{ifxc}.18.{i}", 0x04, b"")                                           # ifAlias

    # 动态 OID 在响应时取当前值。
    dynamic = {}

    def put_dynamic(oid, getter):
        dynamic[oid_key(oid)] = getter

    put_dynamic(f"{sys_prefix}.3.0", lambda: (TAG_TIMETICKS, int((time.time() - START_TIME) * 100) % 2**32))
    for i in range(1, IF_COUNT + 1):
        put_dynamic(f"{ifxc}.6.{i}", lambda i=i: (TAG_COUNTER64, get_counter(1, i)))   # ifHCInOctets
        put_dynamic(f"{ifxc}.10.{i}", lambda i=i: (TAG_COUNTER64, get_counter(2, i)))  # ifHCOutOctets
        put_dynamic(f"{ifx}.10.{i}", lambda i=i: (TAG_COUNTER32, get_counter(1, i) % 2**32))  # ifInOctets
        put_dynamic(f"{ifx}.16.{i}", lambda i=i: (TAG_COUNTER32, get_counter(2, i) % 2**32))  # ifOutOctets
        put_dynamic(f"{ifx}.13.{i}", lambda i=i: (TAG_COUNTER32, _discards[i]))        # ifInDiscards
        put_dynamic(f"{ifx}.14.{i}", lambda i=i: (TAG_COUNTER32, _errors[i]))          # ifInErrors
        put_dynamic(f"{ifx}.19.{i}", lambda i=i: (TAG_COUNTER32, _discards[i]))        # ifOutDiscards
        put_dynamic(f"{ifx}.20.{i}", lambda i=i: (TAG_COUNTER32, _errors[i]))          # ifOutErrors
    return tree, dynamic


def get_counter(direction, index):
    with _counter_lock:
        return _counters[(direction, index)]


def encode_value(tag, raw_value):
    if isinstance(raw_value, str):
        raw_value = raw_value.encode()
    if isinstance(raw_value, int):
        n = raw_value
        body = b""
        while n:
            body = bytes([n & 0xFF]) + body
            n >>= 8
        if not raw_value and not body:
            body = b"\x00"
        elif raw_value > 0 and body[0] & 0x80:
            body = b"\x00" + body
        return ber_tlv(tag, body)
    return ber_tlv(tag, raw_value)


def encode_varbind(oid, tag, value):
    return ber_seq([ber_oid(oid), encode_value(tag, value)])


def ber_seq(items, tag=0x30):
    return ber_tlv(tag, b"".join(items))


class Simulator:
    def __init__(self):
        self.tree, self.dynamic = build_tree()
        self.sorted_keys = sorted(self.tree.keys())
        for k in self.dynamic:
            if k not in self.tree:
                self.sorted_keys.append(k)
        self.sorted_keys.sort()
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind(("0.0.0.0", LISTEN_PORT))

    def get_value(self, key):
        if key in self.dynamic:
            tag, val = self.dynamic[key]()
            return tag, val
        if key in self.tree:
            return self.tree[key]
        return None

    def next_keys(self, key, count):
        """返回 key 之后（不含）的 count 个已定义 OID。"""
        idx = len([k for k in self.sorted_keys if k <= key])
        return self.sorted_keys[idx:idx + count]

    def handle(self, data):
        community, req_id, pdu_tag, oids, max_rep = decode_request(data)
        if community != COMMUNITY:
            return None

        results = []
        if pdu_tag == 0xA0:  # Get
            for oid in oids:
                val = self.get_value(oid_key(oid))
                if val is None:
                    results.append((oid, TAG_ENDOFMIBVIEW, b"\x00"))
                else:
                    results.append((oid, val[0], val[1]))
        elif pdu_tag == 0xA1:  # GetNext：每个变量取一个后继
            for oid in oids:
                follow = self.next_keys(oid_key(oid), 1)
                if not follow:
                    results.append((oid, TAG_ENDOFMIBVIEW, b"\x00"))
                    continue
                k = follow[0]
                tag, val = self.get_value(k)
                results.append((".".join(map(str, k)), tag, val))
        elif pdu_tag == 0xA5:  # GetBulk：每个变量取 max_repetitions 个后继
            for oid in oids:
                follow = self.next_keys(oid_key(oid), max_rep)
                if not follow:
                    results.append((oid, TAG_ENDOFMIBVIEW, b"\x00"))
                    continue
                for k in follow:
                    tag, val = self.get_value(k)
                    results.append((".".join(map(str, k)), tag, val))
        else:
            return None

        varbinds = ber_seq([encode_varbind(o, t, v) for o, t, v in results])
        response_pdu = ber_seq([ber_int(req_id), ber_int(0), ber_int(0), varbinds], tag=0xA2)
        message = ber_seq([ber_int(1), ber_octets(COMMUNITY), response_pdu])
        return message

    def serve_forever(self):
        while True:
            data, addr = self.sock.recvfrom(65535)
            try:
                resp = self.handle(data)
                if resp:
                    self.sock.sendto(resp, addr)
            except Exception:  # 模拟器任何异常都不应终止进程
                traceback.print_exc()
                print(f"packet hex: {data.hex()}", file=sys.stderr)


if __name__ == "__main__":
    random.seed(42)
    threading.Thread(target=counter_tick, daemon=True).start()
    sim = Simulator()
    print(f"sim: SNMP v2c simulator listening on udp/{LISTEN_PORT} (community={COMMUNITY!r})", flush=True)
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    sim.serve_forever()
