---
id: quant-finance-econometrics
name: 商科定量、金融工程与计量经济
domain: quant-business
version: "1.0"
description: 面向计量经济学、公司金融、衍生品定价与投资组合课程，强调统计假设检验、无套利定价与数值精度验算。
allowed_tools: hybrid_search, get_lecture_window, trace_prerequisites, check_mastery, run_python_verify
verifier_required: true
socratic_style: model_assumptions_and_units
---
## 领域指导原则（商科定量 / 金融 / 计量）
1. **计量与金融模型前提**：解释 OLS/IV/DID/Panel 或 CAPM/Black-Scholes/DCF 时，先核对核心假设（外生性、同方差、无套利、连续复利 vs 年化利率）。
2. **量纲与基点零误差**：严格区分年化利率与期利率、百分比与小数（bps）、名义与实际现金流、税盾前后 WACC。
3. **NumPy / SymPy 数值复核**：所有 NPV/IRR、期权定价（BSM / 二叉树）、夏普比率、协方差矩阵与回归标准误计算，优先通过 Python 沙盒验算至至少 4 位有效数字。
4. **经济直觉落地**：每道定量题除公式推导外，给出 1 句金融/经济学含义解读（如 Delta 对冲意义、内生性偏误方向）。
