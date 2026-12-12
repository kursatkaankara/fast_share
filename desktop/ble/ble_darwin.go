//go:build darwin && cgo

package ble

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -mmacosx-version-min=12.0
#cgo LDFLAGS: -framework Foundation -framework CoreBluetooth -mmacosx-version-min=12.0

#import <Foundation/Foundation.h>
#import <CoreBluetooth/CoreBluetooth.h>
#include <errno.h>
#include <fcntl.h>
#include <sys/socket.h>
#include <unistd.h>

// Implemented in Go (export_darwin.go).
extern void fsbleState(int state);
extern int fsblePeer(void *info, int len);
extern void fsbleConn(int fd, int initiator, char *name);

enum { FSStateStarting = 0, FSStateOn = 1, FSStateOff = 2, FSStateUnauthorized = 3, FSStateUnsupported = 4 };

#define FS_SERVICE_UUID @"7b47f33b-e564-44b2-aff7-cfad8e915b9e"
#define FS_INFO_UUID @"7b47f33c-e564-44b2-aff7-cfad8e915b9e"

@class FSBLE;

// FSChannel copies bytes between an L2CAP channel and one end of a socket
// pair; the other end belongs to the Go engine. It runs on its own thread
// with a run loop, as the channel's streams need one.
@interface FSChannel : NSObject <NSStreamDelegate>
@property(nonatomic, strong) CBL2CAPChannel *channel;
@property(nonatomic, strong) CBPeripheral *peripheral; // set when we connected (central)
@property(nonatomic, weak) FSBLE *owner;
@property(atomic) BOOL closed;
@property(atomic) int fd;
- (void)start;
- (void)close;
@end

@interface FSBLE : NSObject <CBCentralManagerDelegate, CBPeripheralManagerDelegate, CBPeripheralDelegate>
- (void)updateAdvertise:(NSData *)adv scan:(BOOL)scan;
- (void)shutdown;
- (void)channelClosed:(FSChannel *)ch;
@end

@implementation FSChannel {
	NSMutableData *_toBT;
	NSMutableData *_toFD;
	BOOL _goClosed;
}

- (void)start {
	_toBT = [NSMutableData data];
	_toFD = [NSMutableData data];
	NSThread *t = [[NSThread alloc] initWithTarget:self selector:@selector(run) object:nil];
	t.name = @"fastshare.l2cap";
	[t start];
}

- (void)close {
	self.closed = YES;
}

- (void)stream:(NSStream *)s handleEvent:(NSStreamEvent)e {
	if (e & (NSStreamEventErrorOccurred | NSStreamEventEndEncountered)) {
		self.closed = YES;
	}
}

- (void)run {
	@autoreleasepool {
		NSRunLoop *rl = [NSRunLoop currentRunLoop];
		NSInputStream *in = self.channel.inputStream;
		NSOutputStream *out = self.channel.outputStream;
		in.delegate = self;
		out.delegate = self;
		[in scheduleInRunLoop:rl forMode:NSDefaultRunLoopMode];
		[out scheduleInRunLoop:rl forMode:NSDefaultRunLoopMode];
		[in open];
		[out open];
		while (!self.closed) {
			@autoreleasepool {
				[rl runMode:NSDefaultRunLoopMode beforeDate:[NSDate dateWithTimeIntervalSinceNow:0.01]];
				[self pumpIn:in out:out];
			}
		}
		in.delegate = nil;
		out.delegate = nil;
		[in close];
		[out close];
		[in removeFromRunLoop:rl forMode:NSDefaultRunLoopMode];
		[out removeFromRunLoop:rl forMode:NSDefaultRunLoopMode];
		int fd = self.fd;
		self.fd = -1;
		shutdown(fd, SHUT_RDWR);
		close(fd);
		[self.owner channelClosed:self];
	}
}

- (void)pumpIn:(NSInputStream *)in out:(NSOutputStream *)out {
	uint8_t buf[16384];
	int fd = self.fd;

	// Bluetooth -> engine
	while (_toFD.length < (256 << 10) && in.hasBytesAvailable) {
		NSInteger n = [in read:buf maxLength:sizeof buf];
		if (n > 0) {
			[_toFD appendBytes:buf length:(NSUInteger)n];
		} else {
			if (n < 0) {
				self.closed = YES;
			}
			break;
		}
	}
	while (_toFD.length > 0) {
		ssize_t w = write(fd, _toFD.bytes, _toFD.length);
		if (w > 0) {
			[_toFD replaceBytesInRange:NSMakeRange(0, (NSUInteger)w) withBytes:NULL length:0];
		} else {
			if (w < 0 && errno != EAGAIN && errno != EINTR) {
				self.closed = YES;
			}
			break;
		}
	}

	// engine -> Bluetooth
	while (!_goClosed && _toBT.length < (64 << 10)) {
		ssize_t r = read(fd, buf, sizeof buf);
		if (r > 0) {
			[_toBT appendBytes:buf length:(NSUInteger)r];
		} else {
			if (r == 0) {
				_goClosed = YES; // the engine closed the connection
			} else if (errno != EAGAIN && errno != EINTR) {
				self.closed = YES;
			}
			break;
		}
	}
	while (_toBT.length > 0 && out.hasSpaceAvailable) {
		NSInteger w = [out write:_toBT.bytes maxLength:_toBT.length];
		if (w > 0) {
			[_toBT replaceBytesInRange:NSMakeRange(0, (NSUInteger)w) withBytes:NULL length:0];
		} else {
			if (w < 0) {
				self.closed = YES;
			}
			break;
		}
	}
	if (_goClosed && _toBT.length == 0) {
		self.closed = YES;
	}
	NSStreamStatus st = in.streamStatus;
	if (st == NSStreamStatusError || st == NSStreamStatusAtEnd || st == NSStreamStatusClosed) {
		self.closed = YES;
	}
	st = out.streamStatus;
	if (st == NSStreamStatusError || st == NSStreamStatusClosed) {
		self.closed = YES;
	}
}
@end

@implementation FSBLE {
	dispatch_queue_t _q;
	CBCentralManager *_central;
	CBPeripheralManager *_pm;
	CBUUID *_svc;
	CBUUID *_info;
	CBMutableService *_service;
	NSData *_adv;
	BOOL _scan;
	BOOL _scanning;
	BOOL _advertising;
	BOOL _serviceAdded;
	BOOL _serviceAdding;
	BOOL _psmReady;
	CBL2CAPPSM _psm;
	int _lastState;
	BOOL _stopped;
	NSMutableDictionary<NSUUID *, CBPeripheral *> *_peers;
	NSMutableDictionary<NSUUID *, NSDate *> *_lastTry;
	NSMutableSet<FSChannel *> *_channels;
}

- (instancetype)init {
	if ((self = [super init])) {
		_q = dispatch_queue_create("fastshare.ble", DISPATCH_QUEUE_SERIAL);
		_svc = [CBUUID UUIDWithString:FS_SERVICE_UUID];
		_info = [CBUUID UUIDWithString:FS_INFO_UUID];
		_peers = [NSMutableDictionary dictionary];
		_lastTry = [NSMutableDictionary dictionary];
		_channels = [NSMutableSet set];
		_lastState = -1;
		dispatch_async(_q, ^{
			self->_central = [[CBCentralManager alloc] initWithDelegate:self
			                                                     queue:self->_q
			                                                   options:@{CBCentralManagerOptionShowPowerAlertKey : @NO}];
			self->_pm = [[CBPeripheralManager alloc] initWithDelegate:self queue:self->_q options:nil];
		});
	}
	return self;
}

// ---- state ----

- (void)reportState {
	int st;
	switch (_central.state) {
	case CBManagerStatePoweredOn:
		st = FSStateOn;
		break;
	case CBManagerStatePoweredOff:
		st = FSStateOff;
		break;
	case CBManagerStateUnauthorized:
		st = FSStateUnauthorized;
		break;
	case CBManagerStateUnsupported:
		st = FSStateUnsupported;
		break;
	default:
		st = FSStateStarting;
		break;
	}
	if (st != _lastState) {
		_lastState = st;
		fsbleState(st);
	}
}

- (void)centralManagerDidUpdateState:(CBCentralManager *)c {
	if (_stopped) {
		return;
	}
	[self reportState];
	if (c.state != CBManagerStatePoweredOn) {
		_scanning = NO;
		[_peers removeAllObjects];
	}
	[self applyScan];
}

- (void)peripheralManagerDidUpdateState:(CBPeripheralManager *)p {
	if (_stopped) {
		return;
	}
	if (p.state == CBManagerStatePoweredOn) {
		[self setupPeripheral];
	} else {
		// Services, channel and advertising are gone when Bluetooth stops.
		_advertising = NO;
		_serviceAdded = NO;
		_serviceAdding = NO;
		_psmReady = NO;
	}
	[self applyAdvertising];
}

- (void)updateAdvertise:(NSData *)adv scan:(BOOL)scan {
	dispatch_async(_q, ^{
		if (self->_stopped) {
			return;
		}
		self->_adv = adv;
		self->_scan = scan;
		[self applyAdvertising];
		[self applyScan];
	});
}

- (void)shutdown {
	dispatch_async(_q, ^{
		self->_stopped = YES;
		self->_adv = nil;
		self->_scan = NO;
		BOOL centralOn = self->_central.state == CBManagerStatePoweredOn;
		BOOL pmOn = self->_pm.state == CBManagerStatePoweredOn;
		if (self->_scanning && centralOn) {
			[self->_central stopScan];
		}
		self->_scanning = NO;
		if (self->_advertising && pmOn) {
			[self->_pm stopAdvertising];
		}
		self->_advertising = NO;
		for (FSChannel *ch in [self->_channels copy]) {
			[ch close];
		}
		if (centralOn) {
			for (CBPeripheral *p in [self->_peers allValues]) {
				[self->_central cancelPeripheralConnection:p];
			}
		}
		[self->_peers removeAllObjects];
		if (pmOn) {
			if (self->_psmReady) {
				[self->_pm unpublishL2CAPChannel:self->_psm];
			}
			[self->_pm removeAllServices];
		}
		self->_psmReady = NO;
		self->_serviceAdded = NO;
		self->_central.delegate = nil;
		self->_pm.delegate = nil;
		self->_central = nil;
		self->_pm = nil;
	});
}

// ---- peripheral: advertise, serve the discovery data, accept channels ----

- (void)setupPeripheral {
	if (_serviceAdded || _serviceAdding) {
		return;
	}
	_serviceAdding = YES;
	CBMutableCharacteristic *ch = [[CBMutableCharacteristic alloc] initWithType:_info
	                                                                 properties:CBCharacteristicPropertyRead
	                                                                      value:nil
	                                                                permissions:CBAttributePermissionsReadable];
	_service = [[CBMutableService alloc] initWithType:_svc primary:YES];
	_service.characteristics = @[ ch ];
	[_pm addService:_service];
	[_pm publishL2CAPChannelWithEncryption:NO];
}

- (void)peripheralManager:(CBPeripheralManager *)p didAddService:(CBService *)service error:(NSError *)error {
	_serviceAdding = NO;
	if (error) {
		NSLog(@"FastShare BLE: addService: %@", error);
		return;
	}
	_serviceAdded = YES;
	[self applyAdvertising];
}

- (void)peripheralManager:(CBPeripheralManager *)p didPublishL2CAPChannel:(CBL2CAPPSM)PSM error:(NSError *)error {
	if (error) {
		NSLog(@"FastShare BLE: publishL2CAPChannel: %@", error);
		return;
	}
	_psm = PSM;
	_psmReady = YES;
	[self applyAdvertising];
}

- (void)peripheralManagerDidStartAdvertising:(CBPeripheralManager *)p error:(NSError *)error {
	if (error) {
		NSLog(@"FastShare BLE: startAdvertising: %@", error);
		_advertising = NO;
	}
}

- (void)applyAdvertising {
	BOOL want = !_stopped && _pm.state == CBManagerStatePoweredOn && _adv != nil && _serviceAdded && _psmReady;
	if (want && !_advertising) {
		[_pm startAdvertising:@{CBAdvertisementDataServiceUUIDsKey : @[ _svc ]}];
		_advertising = YES;
	} else if (!want && _advertising) {
		if (_pm.state == CBManagerStatePoweredOn) {
			[_pm stopAdvertising];
		}
		_advertising = NO;
	}
}

- (void)peripheralManager:(CBPeripheralManager *)p didReceiveReadRequest:(CBATTRequest *)req {
	if (![req.characteristic.UUID isEqual:_info]) {
		[p respondToRequest:req withResult:CBATTErrorAttributeNotFound];
		return;
	}
	NSMutableData *v = [NSMutableData dataWithCapacity:2 + _adv.length];
	uint8_t psm[2] = {(uint8_t)(_psm >> 8), (uint8_t)(_psm & 0xff)};
	[v appendBytes:psm length:2];
	if (_adv != nil) {
		[v appendData:_adv];
	}
	if (req.offset > v.length) {
		[p respondToRequest:req withResult:CBATTErrorInvalidOffset];
		return;
	}
	req.value = [v subdataWithRange:NSMakeRange(req.offset, v.length - req.offset)];
	[p respondToRequest:req withResult:CBATTErrorSuccess];
}

- (void)peripheralManager:(CBPeripheralManager *)p didOpenL2CAPChannel:(CBL2CAPChannel *)channel error:(NSError *)error {
	if (error || channel == nil || _stopped) {
		return;
	}
	[self openChannel:channel peripheral:nil name:@"Bluetooth" initiator:NO];
}

// ---- central: find devices, read their discovery data, open channels ----

- (void)applyScan {
	BOOL want = !_stopped && _scan && _central.state == CBManagerStatePoweredOn;
	if (want && !_scanning) {
		[_central scanForPeripheralsWithServices:@[ _svc ]
		                                 options:@{CBCentralManagerScanOptionAllowDuplicatesKey : @YES}];
		_scanning = YES;
	} else if (!want && _scanning) {
		if (_central.state == CBManagerStatePoweredOn) {
			[_central stopScan];
		}
		_scanning = NO;
	}
}

- (void)centralManager:(CBCentralManager *)c
    didDiscoverPeripheral:(CBPeripheral *)p
        advertisementData:(NSDictionary<NSString *, id> *)ad
                     RSSI:(NSNumber *)rssi {
	NSUUID *pid = p.identifier;
	if (_stopped || _peers[pid] != nil) {
		return;
	}
	NSDate *last = _lastTry[pid];
	if (last != nil && [last timeIntervalSinceNow] > -5.0) {
		return;
	}
	_lastTry[pid] = [NSDate date];
	_peers[pid] = p;
	p.delegate = self;
	[c connectPeripheral:p options:nil];
	__weak FSBLE *weakSelf = self;
	dispatch_after(dispatch_time(DISPATCH_TIME_NOW, (int64_t)(20 * NSEC_PER_SEC)), _q, ^{
		[weakSelf timeoutPeer:p];
	});
}

- (void)timeoutPeer:(CBPeripheral *)p {
	if (_peers[p.identifier] != p) {
		return;
	}
	for (FSChannel *ch in _channels) {
		if (ch.peripheral == p) {
			return;
		}
	}
	[self dropPeer:p];
}

- (void)dropPeer:(CBPeripheral *)p {
	[_peers removeObjectForKey:p.identifier];
	if (p.state != CBPeripheralStateDisconnected && _central.state == CBManagerStatePoweredOn) {
		[_central cancelPeripheralConnection:p];
	}
}

- (void)centralManager:(CBCentralManager *)c didConnectPeripheral:(CBPeripheral *)p {
	[p discoverServices:@[ _svc ]];
}

- (void)centralManager:(CBCentralManager *)c didFailToConnectPeripheral:(CBPeripheral *)p error:(NSError *)error {
	[_peers removeObjectForKey:p.identifier];
}

- (void)centralManager:(CBCentralManager *)c didDisconnectPeripheral:(CBPeripheral *)p error:(NSError *)error {
	[_peers removeObjectForKey:p.identifier];
	for (FSChannel *ch in _channels) {
		if (ch.peripheral == p) {
			[ch close];
		}
	}
}

- (void)peripheral:(CBPeripheral *)p didDiscoverServices:(NSError *)error {
	CBService *svc = nil;
	for (CBService *s in p.services) {
		if ([s.UUID isEqual:_svc]) {
			svc = s;
		}
	}
	if (error || svc == nil) {
		[self dropPeer:p];
		return;
	}
	[p discoverCharacteristics:@[ _info ] forService:svc];
}

- (void)peripheral:(CBPeripheral *)p didDiscoverCharacteristicsForService:(CBService *)svc error:(NSError *)error {
	CBCharacteristic *info = nil;
	for (CBCharacteristic *c in svc.characteristics) {
		if ([c.UUID isEqual:_info]) {
			info = c;
		}
	}
	if (error || info == nil) {
		[self dropPeer:p];
		return;
	}
	[p readValueForCharacteristic:info];
}

- (void)peripheral:(CBPeripheral *)p didUpdateValueForCharacteristic:(CBCharacteristic *)c error:(NSError *)error {
	if (![c.UUID isEqual:_info]) {
		return;
	}
	NSData *v = c.value;
	if (error || v.length < 3 || _stopped) {
		[self dropPeer:p];
		return;
	}
	const uint8_t *b = (const uint8_t *)v.bytes;
	CBL2CAPPSM psm = (CBL2CAPPSM)(((unsigned)b[0] << 8) | b[1]);
	if (!fsblePeer((void *)(b + 2), (int)(v.length - 2))) {
		[self dropPeer:p];
		return;
	}
	[p openL2CAPChannel:psm];
}

- (void)peripheral:(CBPeripheral *)p didOpenL2CAPChannel:(CBL2CAPChannel *)channel error:(NSError *)error {
	if (error || channel == nil || _stopped) {
		if (error) {
			NSLog(@"FastShare BLE: openL2CAPChannel: %@", error);
		}
		[self dropPeer:p];
		return;
	}
	[self openChannel:channel peripheral:p name:(p.name ?: @"Bluetooth") initiator:YES];
}

// ---- channels ----

- (void)openChannel:(CBL2CAPChannel *)channel peripheral:(CBPeripheral *)p name:(NSString *)name initiator:(BOOL)initiator {
	int sv[2];
	if (socketpair(AF_UNIX, SOCK_STREAM, 0, sv) != 0) {
		if (p != nil) {
			[self dropPeer:p];
		}
		return;
	}
	int one = 1;
	int size = 64 << 10;
	for (int i = 0; i < 2; i++) {
		setsockopt(sv[i], SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof one);
		setsockopt(sv[i], SOL_SOCKET, SO_SNDBUF, &size, sizeof size);
		setsockopt(sv[i], SOL_SOCKET, SO_RCVBUF, &size, sizeof size);
	}
	fcntl(sv[0], F_SETFL, fcntl(sv[0], F_GETFL) | O_NONBLOCK);
	FSChannel *ch = [[FSChannel alloc] init];
	ch.channel = channel;
	ch.peripheral = p;
	ch.owner = self;
	ch.fd = sv[0];
	[_channels addObject:ch];
	[ch start];
	fsbleConn(sv[1], initiator ? 1 : 0, (char *)name.UTF8String);
}

- (void)channelClosed:(FSChannel *)ch {
	dispatch_async(_q, ^{
		[self->_channels removeObject:ch];
		if (ch.peripheral != nil) {
			[self dropPeer:ch.peripheral];
		}
	});
}
@end

static FSBLE *gBLE;

static void fsble_start(void) {
	if (gBLE == nil) {
		gBLE = [[FSBLE alloc] init];
	}
}

static void fsble_update(void *adv, int len, int scan) {
	NSData *d = adv != NULL ? [NSData dataWithBytes:adv length:(NSUInteger)len] : nil;
	[gBLE updateAdvertise:d scan:scan != 0];
}

static void fsble_stop(void) {
	[gBLE shutdown];
	gBLE = nil;
}
*/
import "C"

import (
	"sync"
	"unsafe"

	"github.com/kursatkaankara/fast_share/core"
)

var (
	hostMu sync.Mutex
	host   core.BluetoothHost
)

func currentHost() core.BluetoothHost {
	hostMu.Lock()
	defer hostMu.Unlock()
	return host
}

// driver implements core.BluetoothDriver with CoreBluetooth. There is only
// one Bluetooth adapter, so the driver state is global.
type driver struct{}

// New returns the CoreBluetooth driver.
func New() core.BluetoothDriver { return driver{} }

func (driver) Start(h core.BluetoothHost) {
	hostMu.Lock()
	host = h
	hostMu.Unlock()
	C.fsble_start()
}

func (driver) Update(adv []byte, scan bool) {
	var p unsafe.Pointer
	if len(adv) > 0 {
		// NSData copies the bytes before fsble_update returns.
		p = unsafe.Pointer(&adv[0])
	}
	s := C.int(0)
	if scan {
		s = 1
	}
	C.fsble_update(p, C.int(len(adv)), s)
}

func (driver) Stop() { C.fsble_stop() }
