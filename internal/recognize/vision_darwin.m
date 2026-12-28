//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <ImageIO/ImageIO.h>
#import <CoreGraphics/CoreGraphics.h>
#import <Vision/Vision.h>
#import <math.h>
#import <string.h>

static char* jsonOutput(id object) {
    if (!object) return NULL;
    NSData* value=[NSJSONSerialization dataWithJSONObject:object options:0 error:NULL];
    if (!value || value.length>16*1024*1024) return NULL;
    return strndup(value.bytes,value.length);
}

char *bqVisionLanguages(void) {
    @autoreleasepool {
        if (@available(macOS 12.0,*)) {
            VNRecognizeTextRequest *req=[[[VNRecognizeTextRequest alloc] init] autorelease];
            req.recognitionLevel=VNRequestTextRecognitionLevelAccurate;
            return jsonOutput([req supportedRecognitionLanguagesAndReturnError:NULL]);
        }
        if (@available(macOS 10.15,*)) return jsonOutput(@[@"en-US"]);
        return NULL;
    }
}

static CGPDFDocumentRef loadDocument(const void *bytes,size_t length) {
    CGDataProviderRef provider=CGDataProviderCreateWithData(NULL,bytes,length,NULL);
    if (!provider) return NULL;
    CGPDFDocumentRef doc=CGPDFDocumentCreateWithProvider(provider);
    CGDataProviderRelease(provider);
    if (doc && (!CGPDFDocumentIsUnlocked(doc)||!CGPDFDocumentAllowsCopying(doc))) {
        CGPDFDocumentRelease(doc);
        return NULL;
    }
    return doc;
}

int bqDocumentPages(const void *bytes,size_t length) {
    CGPDFDocumentRef doc=loadDocument(bytes,length);
    if (!doc) return 0;
    int count=(int)CGPDFDocumentGetNumberOfPages(doc);
    CGPDFDocumentRelease(doc);
    return count;
}

static CGImageRef renderPage(CGPDFDocumentRef doc, int index) {
    CGPDFPageRef page=CGPDFDocumentGetPage(doc,index);
    if (!page) return NULL;
    CGRect crop=CGPDFPageGetBoxRect(page,kCGPDFCropBox);
    CGFloat w=crop.size.width, h=crop.size.height;
    if (!isfinite(w)||!isfinite(h)||w<1||h<1||w>1e6||h>1e6) return NULL;
    if (CGPDFPageGetRotationAngle(page)%180!=0) { CGFloat tmp=w;w=h;h=tmp; }
    CGFloat scale=MIN(4.0,2400.0/MAX(w,h));
    CGRect dest=CGRectMake(0,0,ceil(w*scale),ceil(h*scale));
    CGColorSpaceRef colors=CGColorSpaceCreateDeviceRGB();
    CGContextRef ctx=CGBitmapContextCreate(NULL,dest.size.width,dest.size.height,8,0,colors,(CGBitmapInfo)kCGImageAlphaPremultipliedLast);
    CGColorSpaceRelease(colors);
    if (!ctx) return NULL;
    CGContextSetRGBFillColor(ctx,1,1,1,1);
    CGContextFillRect(ctx,dest);
    CGContextScaleCTM(ctx,scale,scale);
    CGContextConcatCTM(ctx,CGPDFPageGetDrawingTransform(page,kCGPDFCropBox,CGRectMake(0,0,w,h),0,true));
    CGContextDrawPDFPage(ctx,page);
    CGImageRef img=CGBitmapContextCreateImage(ctx);
    CGContextRelease(ctx);
    return img;
}

char *bqReadDocument(const void *bytes,size_t length,int page,const char *language) {
    @autoreleasepool {
        if (@available(macOS 10.15,*)) {
            @try {
                VNImageRequestHandler *handler=nil;
                if (page>0) {
                    CGPDFDocumentRef doc=loadDocument(bytes,length);
                    if (!doc) return NULL;
                    CGImageRef img=renderPage(doc,page);
                    CGPDFDocumentRelease(doc);
                    if (!img) return NULL;
                    handler=[[[VNImageRequestHandler alloc] initWithCGImage:img options:@{}] autorelease];
                    CGImageRelease(img);
                } else {
                    NSData* data=[NSData dataWithBytes:bytes length:length];
                    handler=[[[VNImageRequestHandler alloc] initWithData:data options:@{}] autorelease];
                }
                VNRecognizeTextRequest* request=[[[VNRecognizeTextRequest alloc] init] autorelease];
                request.recognitionLevel=VNRequestTextRecognitionLevelAccurate;
                request.usesLanguageCorrection=YES;
                if (language && language[0]) {
                    NSString* lang=[NSString stringWithUTF8String:language];
                    request.recognitionLanguages=@[lang];
                } else if (@available(macOS 13.0,*)) {
                    request.automaticallyDetectsLanguage=YES;
                } else if (@available(macOS 11.0,*)) {
                    request.recognitionLanguages=@[@"zh-Hans",@"en-US"];
                }
                NSError *error=nil;
                if (![handler performRequests:@[request] error:&error]) return NULL;
                NSMutableArray *found=[NSMutableArray array];
                for (VNRecognizedTextObservation *obs in request.results) {
                    VNRecognizedText *best=[[obs topCandidates:1] firstObject];
                    if (!best || !best.string.length) continue;
                    CGRect box=obs.boundingBox;
                    [found addObject:@{@"text":best.string,@"x":@(CGRectGetMinX(box)),
                      @"y":@(1-CGRectGetMaxY(box)),@"w":@(box.size.width),@"h":@(box.size.height),
                      @"confidence":@(best.confidence)}];
                    if (found.count>16384) return NULL;
                }
                return jsonOutput(found);
            } @catch (NSException *exception) {
                return NULL;
            }
        }
        return NULL;
    }
}
