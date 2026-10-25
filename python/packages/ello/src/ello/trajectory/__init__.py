"""Trajectory：一次运行的训练与评测事实，从会话记录切出，每次运行一个 JSON 文件。"""

from .build import build_trajectory
from .models import (
    TRAJECTORY_VERSION,
    EnvironmentRef,
    Outcome,
    Quality,
    QualityFlag,
    ReplaySpec,
    StepRole,
    Trajectory,
    TrajectoryMetadata,
    TrajectoryStep,
)
from .recorder import TrajectoryRecorder, trajectory_path

__all__ = [
    "TRAJECTORY_VERSION",
    "EnvironmentRef",
    "Outcome",
    "Quality",
    "QualityFlag",
    "ReplaySpec",
    "StepRole",
    "Trajectory",
    "TrajectoryMetadata",
    "TrajectoryRecorder",
    "TrajectoryStep",
    "build_trajectory",
    "trajectory_path",
]
