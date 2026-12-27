"""Run the training option and formatting checks with the Python standard library."""

import sys
import unittest
from pathlib import Path
from unittest.mock import Mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "internal" / "native" / "worker"))
from accelerator import loader_options
from finetune import extract_answer, reward_fn
from samples import messages, s3_files


class WorkerOptions(unittest.TestCase):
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
