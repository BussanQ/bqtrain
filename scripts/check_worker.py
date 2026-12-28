"""Run the training option and formatting checks with the Python standard library."""

import sys
import unittest
from pathlib import Path
from unittest.mock import Mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "internal" / "native" / "worker"))
from accelerator import loader_options
from finetune import extract_answer, reward_fn
from review import prepare_model
from samples import messages, s3_files


class WorkerOptions(unittest.TestCase):
    def test_offload_statistics(self):
        from types import SimpleNamespace
        from offload import OffloadMeter

        swap = SimpleNamespace(indices=[1, 3], device=SimpleNamespace(index=1))
        stats = dict(
            state={1: "copying", 3: "disk"},
            swapped=[1, 3],
            copies=2,
            host_bytes=100,
            total_layers=6,
            timing=True,
            compute_ms=4,
            disk_dir="private",
            current=1,
            copy_ms=float("inf"),
        )
        swap.stats = Mock(return_value=stats)
        part = SimpleNamespace(_unsloth_block_swap=swap)
        model = SimpleNamespace(modules=lambda: [part, part])
        meter = OffloadMeter()
        event = meter.sample(model, None, 1)
        self.assertEqual(event["layers"], 2)
        self.assertNotIn("private", str(event))
        self.assertNotIn("copy_ms", event["groups"][0]["window"])
        self.assertEqual(event["groups"][0]["positions"][0], {"state": "copying", "index": 1, "device": 1})
        swap.stats.assert_called_once_with(reset=False)
        stats.update(compute_ms=6, copies=3)
        after = meter.sample(model, None, 2, final=True)
        self.assertEqual(after["groups"][0]["window"], {"compute_ms": 2, "copies": 1})
        swap.stats.side_effect = TypeError("unsupported")
        fallback = meter.sample(model, None, 3, final=True)
        self.assertEqual(fallback["groups"][0]["positions"][1]["state"], "unknown")
        self.assertEqual(fallback["groups"][0]["window"], {})
        opt = SimpleNamespace(_unsloth_state_offloader=object())
        self.assertTrue(OffloadMeter().sample(object(), opt, 1)["optimizer"])

    def test_custom_code_is_pinned(self):
        import hashlib
        import tempfile
        from unittest.mock import patch

        def chdir(path):
            return patch.object(Path, "cwd", return_value=Path(path))

        with tempfile.TemporaryDirectory() as tmp, chdir(tmp):
            model = Path.cwd() / "source"
            model.mkdir()
            active = model / "modeling_custom.py"
            active.write_text("name = 'original'")
            (model / "unreviewed.py").write_text("name = 'different'")
            review = {
                "source": str(model),
                "files": {active.name: hashlib.sha256(active.read_bytes()).hexdigest()},
            }
            staged, _ = prepare_model(review)
            self.assertFalse((Path(staged) / "unreviewed.py").exists())
            active.write_text("name = 'modified'")
            self.assertEqual((Path(staged) / active.name).read_text(), "name = 'original'")
            (model / "test").mkdir()
            with chdir(model / "test"), self.assertRaisesRegex(ValueError, "授权"):
                prepare_model(review)

    def test_verified_dataset_revision(self):
        from unittest.mock import patch
        from samples import dataset

        fake = Mock()
        with patch.dict(sys.modules, {"datasets": fake}):
            cfg = {
                "hf_dataset": "sample/data",
                "train_split": "fit",
                "eval_split": "check",
                "_verified_dataset_revision": "abcdef123456",
            }
            dataset(cfg)
            fake.load_dataset.assert_called_once_with(
                "sample/data", None, split="fit", streaming=False, revision="abcdef123456"
            )
            dataset(cfg, True)
            fake.load_dataset.assert_called_with(
                "sample/data", None, split="check", streaming=False, revision="abcdef123456"
            )
            dataset({"hf_dataset": "sample/data"})
            fake.load_dataset.assert_called_with("sample/data", None, split="train", streaming=False)

    def test_s3_sources(self):
        fs = Mock()
        self.assertEqual(s3_files(fs, "bucket", "/file.tsv"), ("tsv", ["bucket/file.tsv"]))
        fs.find.assert_not_called()
        fs.find.return_value = [
            "bucket/train/b.jsonl",
            "bucket/train/license.md",
            "bucket/train/a.json",
            "bucket/train-other/hidden.json",
            "other/train/hidden.json",
        ]
        self.assertEqual(
            s3_files(fs, "bucket", "train/"), ("json", ["bucket/train/a.json", "bucket/train/b.jsonl"])
        )
        fs.find.assert_called_once_with("bucket", prefix="train/")
        fs.find.return_value.append("bucket/train/c.parquet")
        with self.assertRaisesRegex(ValueError, "多种文件格式"):
            s3_files(fs, "bucket", "train/")
        with self.assertRaisesRegex(ValueError, "没有找到"):
            s3_files(fs, "bucket", "missing/")

    def load(self, values, full=False, gguf=None, rank=0):
        return loader_options({"load_in_4bit": True, **values}, "test/model", gguf, full, "unsloth", rank)

    def test_qat_is_applied_at_the_correct_stage(self):
        options, adapter = self.load({"qat_scheme": "int4", "qat_distill": 0.2})
        self.assertNotIn("qat_scheme", options)
        self.assertEqual(adapter, {"qat_scheme": "int4", "qat_distill": 0.2})
        self.assertFalse(options["load_in_4bit"])
        options, adapter = self.load({"qat_scheme": "int8"}, full=True)
        self.assertEqual(options["qat_scheme"], "int8")
        self.assertEqual(adapter, {})

    def test_rank_and_budgets_are_relative_to_selected_gpus(self):
        config = {
            "gpu_ids": [2, 0],
            "offload_vram_gb_per_device": [1.5, None, 4],
            "offload_layers": "auto",
            "prefetch_depth": 3,
        }
        options, _ = self.load(config)
        self.assertEqual(options["prefetch_depth"], 3)
        self.assertEqual(options["device_map"], "unsloth")
        self.assertEqual(options["device_map_planner_kwargs"]["max_memory"], {0: "4096MiB", 1: "1536MiB"})
        options, _ = self.load({"gpu_ids": [2, 0], "parallel_mode": "ddp"}, rank=1)
        self.assertEqual(options["device_map"], {"": 1})
        self.assertNotIn("device_map_planner_kwargs", options)
        self.assertFalse(options["trust_remote_code"])

    def test_precision_flags(self):
        options, _ = self.load({"gpu_ids": None}, gguf="tiny-F16.gguf")
        self.assertFalse(options["load_in_4bit"])
        self.assertEqual(options["gguf_file"], "tiny-F16.gguf")
        for name, desired in [("fp8", True), ("fp8_block", "block")]:
            options, _ = self.load({"lora_base_precision": name})
            self.assertEqual(options["load_in_fp8"], desired)
            self.assertFalse(options["load_in_4bit"])

    def test_reward_extraction(self):
        self.assertEqual(extract_answer("reasoning\n#### 27", {}), "27")
        self.assertEqual(extract_answer(r"\boxed{x^{2}}", {"extract": "boxed"}), "x^{2}")
        reward = reward_fn({"type": "numeric_match", "weight": 0.5, "tolerance": 0.005})
        self.assertEqual(reward(["<answer>1.003</answer>", "6"], ["1", "5"]), [0.5, 0.0])
        with self.assertRaises(ValueError):
            reward(["1"], [""])

    def test_mapping(self):
        row = messages(
            {"title": "question", "result": 1},
            {
                "custom_format_mapping": {
                    "title": "user",
                    "result": "assistant",
                    "__label_mapping": {"1": "yes"},
                    "__system_prompt": "Help",
                }
            },
        )
        self.assertEqual([r["content"] for r in row], ["Help", "question", "yes"])


if __name__ == "__main__":
    unittest.main()
