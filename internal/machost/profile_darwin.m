// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
#import "profile_darwin.h"
#import <IOUSBHost/IOUSBHost.h>
#include <string.h>

static uint16_t le16(const uint8_t *p) { return (uint16_t)p[0] | ((uint16_t)p[1] << 8); }
static BOOL fail(NSError **error, NSString *message) {
 if(error)*error=[NSError errorWithDomain:@"VCOMUSBDeviceProfile" code:1 userInfo:@{NSLocalizedDescriptionKey:message}];return NO;
}
@implementation VCOMUSBDeviceProfile
- (instancetype)initWithDeviceDescriptor:(NSData *)device configurationDescriptor:(NSData *)configuration speed:(uint32_t)speed error:(NSError **)error {
 if(!(self=[super init]))return nil;
 if(device.length!=18)return fail(error,@"Device descriptor must be exactly 18 bytes")?self:nil;
 const uint8_t *d=device.bytes;
 if(d[0]!=18||d[1]!=1)return fail(error,@"Invalid device descriptor")?self:nil;
 // USB/IP speed values are Linux usb_device_speed (1 low, 2 full, 3 high).
 if(speed<1||speed>3)return fail(error,@"Only USB/IP low, full, and high speed are supported")?self:nil;
 if((speed==1&&d[7]!=8)||(speed==3&&d[7]!=64)||
    (speed==2&&d[7]!=8&&d[7]!=16&&d[7]!=32&&d[7]!=64))
  return fail(error,@"Endpoint-zero packet size does not match the USB/IP speed")?self:nil;
 const uint8_t *c=configuration.bytes;
 if(configuration.length<9||c[0]!=9||c[1]!=2||le16(c+2)!=configuration.length||c[5]==0)
  return fail(error,@"Invalid USB configuration descriptor")?self:nil;
 NSMutableArray<NSData *> *eps=[NSMutableArray array];
 uint8_t ep0[7]={7,5,0,0,d[7],0,0};
 [eps addObject:[NSData dataWithBytes:ep0 length:sizeof(ep0)]];
 NSMutableDictionary<NSNumber *,NSMutableSet<NSNumber *> *> *interfaces=[NSMutableDictionary dictionary];
 NSMutableDictionary<NSNumber *,NSNumber *> *addressOwners=[NSMutableDictionary dictionary];NSMutableSet<NSNumber *> *endpointKeys=[NSMutableSet set];
 NSInteger current=-1;uint8_t currentAlt=0;NSUInteger expected=0,found=0;BOOL valid=YES,uac1Streaming=NO,bluetoothHCI=NO;
 for(NSUInteger off=9;off<configuration.length;){
  if(configuration.length-off<2){valid=NO;break;}
  NSUInteger n=c[off];if(n<2||n>configuration.length-off){valid=NO;break;}
  if(c[off+1]==4){
   if(current>=0&&expected!=found){valid=NO;break;}
   if(n!=9){valid=NO;break;}
   NSNumber *number=@(c[off+2]),*alternate=@(c[off+3]);
   NSMutableSet *settings=interfaces[number];if(!settings){settings=[NSMutableSet set];interfaces[number]=settings;}
   if([settings containsObject:alternate]){valid=NO;break;}
   [settings addObject:alternate];current=c[off+2];currentAlt=c[off+3];expected=c[off+4];found=0;
   uac1Streaming=c[off+5]==1&&c[off+6]==2&&c[off+7]==0;
   // Bluetooth HCI USB functions are found both with the class-defined
   // E0/01/01 tuple and with vendor-specific FF/01/01 interfaces. Some
   // Broadcom reference descriptors use the latter, including the idle SCO
   // alternate whose isochronous endpoints have wMaxPacketSize == 0.
   bluetoothHCI=(c[off+5]==0xe0||c[off+5]==0xff)&&c[off+6]==1&&c[off+7]==1;
  }else if(c[off+1]==5){
   if(current<0||n<7){valid=NO;break;}
   if(n!=7 && (n!=9 || !uac1Streaming || (c[off+3]&3)!=1)){valid=NO;break;}
   uint8_t address=c[off+2],type=c[off+3]&3;uint16_t packet=le16(c+off+4);
   BOOL idleSCO=speed==2&&bluetoothHCI&&currentAlt==0&&address!=0&&c[off+3]==1&&packet==0&&c[off+6]>=1&&c[off+6]<=16;
   NSNumber *key=@(address),*owner=addressOwners[key];
   if((address&0x70)||(address&&!(address&0xf))||(owner&&owner.unsignedCharValue!=(uint8_t)current)){valid=NO;break;}
   uint32_t endpointKey=((uint32_t)current<<16)|((uint32_t)currentAlt<<8)|address;
   if([endpointKeys containsObject:@(endpointKey)]){valid=NO;break;}
   if(address==0){if(type!=0||(packet!=8&&packet!=16&&packet!=32&&packet!=64)){valid=NO;break;}}
   else if(type==2){
    if(c[off+3]!=2){valid=NO;break;}
    if(speed==3){if(packet!=512){valid=NO;break;}}
    else if((packet!=8&&packet!=16&&packet!=32&&packet!=64)||(speed==1&&packet>0)){valid=NO;break;}
   }
   else if(type==1){
    if((c[off+3]&0xc0)!=0||speed==1){valid=NO;break;}
    if(speed==2){if((packet==0&&!idleSCO)||packet>1023||c[off+6]<1||c[off+6]>16){valid=NO;break;}}
    else {uint16_t transactions=(packet>>11)&3;if((packet&0xe000)||!(packet&0x7ff)||(packet&0x7ff)>1024||transactions==3||c[off+6]<1||c[off+6]>16){valid=NO;break;}}
   }
   else if(type==3){
    if(speed==1){if(packet>8||!c[off+6]){valid=NO;break;}}
    else if(speed==3){uint16_t transactions=(packet>>11)&3; if((packet&0xe000)||!(packet&0x7ff)||(packet&0x7ff)>1024||transactions==3||c[off+6]<1||c[off+6]>16){valid=NO;break;}}
    else if(!(packet&0x7ff)||(packet&0x7ff)>64||packet&0xf800||!c[off+6]){valid=NO;break;}
   }
   else {valid=NO;break;}
   addressOwners[key]=@(current);[endpointKeys addObject:@(endpointKey)];
   // Keep idle SCO in the wire descriptor, but do not authorize a data pipe.
   if(idleSCO){found++;off+=n;continue;}
   // The CI endpoint identity uses the standard fields shared by both sizes.
   uint8_t standard[7];memcpy(standard,c+off,sizeof(standard));standard[0]=sizeof(standard);
   [eps addObject:[NSData dataWithBytes:standard length:sizeof(standard)]];found++;
  }
  off+=n;
 }
 if(current>=0&&expected!=found)valid=NO;
 for(NSNumber *number in interfaces)if(![interfaces[number] containsObject:@0])valid=NO;
 if(!valid||interfaces.count==0||interfaces.count!=c[4])return fail(error,@"Unsupported or inconsistent USB interface/endpoint descriptors")?self:nil;
 _deviceDescriptor=[device copy];_configurationDescriptor=[configuration copy];_endpointDescriptors=[eps copy];_usbIPSpeed=speed;
 _hostControllerSpeed=speed==1?IOUSBHostCIDeviceSpeedLow:(speed==2?IOUSBHostCIDeviceSpeedFull:IOUSBHostCIDeviceSpeedHigh);return self;
}
- (uint16_t)vendorID{return le16((const uint8_t*)_deviceDescriptor.bytes+8);}
- (uint16_t)productID{return le16((const uint8_t*)_deviceDescriptor.bytes+10);}
- (uint8_t)configurationValue{return ((const uint8_t*)_configurationDescriptor.bytes)[5];}
@end

int vcom_validate_usb_profile(const uint8_t *device, size_t deviceLength,
                              const uint8_t *configuration, size_t configurationLength,
                              uint32_t speed) {
 if(!device||!configuration)return 1;
 @autoreleasepool {
  NSError *error=nil;
  NSData *deviceData=[NSData dataWithBytes:device length:deviceLength];
  NSData *configurationData=[NSData dataWithBytes:configuration length:configurationLength];
  VCOMUSBDeviceProfile *profile=[[VCOMUSBDeviceProfile alloc] initWithDeviceDescriptor:deviceData
      configurationDescriptor:configurationData speed:speed error:&error];
  if(!profile)return 1;
#if !__has_feature(objc_arc)
  [profile release];
#endif
  return 0;
 }
}
