"""Local text-guided segmentation. Go supplies a fixed model and scratch filenames."""

import json
import sys

import torch
from PIL import Image
from transformers import AutoProcessor


def reply(**fields):
    print("BQ_MASK " + json.dumps(fields, ensure_ascii=False), flush=True)


def load(kind, folder, device):
    if kind == "clipseg":
        from transformers import CLIPSegForImageSegmentation as Model

        Processor = AutoProcessor
    else:
        from transformers import Sam3Model as Model, Sam3Processor as Processor
    kwargs = dict(trust_remote_code=False, local_files_only=True)
    processor = Processor.from_pretrained(folder, **kwargs)
    # CPU half-precision fallback kernels make SAM several times slower on ARM.
    model = Model.from_pretrained(folder, use_safetensors=True, dtype=torch.float32, **kwargs)
    model.to(device).eval()
    return model, processor


def components(selected, limit, size):
    import numpy as np
    from scipy import ndimage

    labels, n = ndimage.label(selected.numpy())
    if n > 100000:
        raise ValueError("选区过于零碎，请提高阈值")
    boxes = ndimage.find_objects(labels)
    valid = [(i + 1, w, h) for i, (h, w) in enumerate(boxes) if min(h.stop - h.start, w.stop - w.start) >= size]
    valid.sort(key=lambda row: (row[1].stop - row[1].start) * (row[2].stop - row[2].start), reverse=True)
    valid = valid[:limit]
    return torch.from_numpy(np.isin(labels, [k for k, _, _ in valid])), [
        [x.start, y.start, x.stop, y.stop] for _, x, y in valid
    ]


@torch.inference_mode()
def mask(kind, model, processor, device, request):
    with Image.open(request["source"], formats=["PNG"]) as raw:
        rgb = raw.convert("RGB")
    width, height = rgb.size
    threshold = request["threshold"]
    combined = torch.zeros((height, width), dtype=torch.bool)
    counts = []
    features = None
    for concept in request["concepts"]:
        inputs = processor(text=[concept["name"]], images=[rgb], return_tensors="pt").to(device)
        if kind != "clipseg":
            pixels = inputs.pop("pixel_values")
            if features is None:
                features = model.get_vision_features(pixel_values=pixels)
            inputs["vision_embeds"] = features
        output = model(**inputs)
        if kind == "clipseg":
            score = output.logits.detach().float().cpu().reshape(1, 1, *output.logits.shape[-2:])
            scaled = torch.nn.functional.interpolate(
                score, size=(height, width), mode="bilinear", align_corners=False
            )
            selected = scaled[0, 0].sigmoid() >= threshold
            count = int(selected.any())
        else:
            result = processor.post_process_instance_segmentation(
                output, threshold=threshold, mask_threshold=0.5, target_sizes=[(height, width)]
            )[0]
            masks = result["masks"]
            count = len(masks)
            selected = masks.any(dim=0).cpu() if count else torch.zeros_like(combined)
        if concept.get("limit") and not concept["exclude"]:
            selected, regions = components(selected, int(concept["limit"]), int(request.get("drop_size", 1)))
            count = len(regions)
        if concept["exclude"]:
            combined &= ~selected
        else:
            combined |= selected
        counts.append(count)
    if request["invert"]:
        combined = ~combined
    coverage = float(combined.float().mean())
    regions = []
    if request.get("detail"):
        from scipy import ndimage
        from PIL import ImageFilter

        combined, regions = components(combined, 20, int(request.get("drop_size", 1)))
        expand = int(request.get("dilation", 0))
        if expand:
            op = ndimage.maximum_filter if expand > 0 else ndimage.minimum_filter
            combined = torch.from_numpy(op(combined.numpy(), 2 * abs(expand) + 1))
    matte = Image.fromarray(combined.numpy().astype("uint8") * 255)
    if request.get("detail") and request.get("feather"):
        matte = matte.filter(ImageFilter.GaussianBlur(request["feather"]))
    matte.save(request["target"], format="PNG")
    return dict(width=width, height=height, coverage=coverage, counts=counts, regions=regions)


def main():
    kind, folder, device = sys.argv[1:]
    model, processor = load(kind, folder, device)
    reply(ready=True)
    for data in sys.stdin:
        try:
            reply(**mask(kind, model, processor, device, json.loads(data)))
        except Exception as e:
            reply(error=type(e).__name__, message=str(e)[:256])


if __name__ == "__main__":
    main()
