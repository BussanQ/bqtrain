package recipe

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/brianvoe/gofakeit/v7"
	"github.com/google/uuid"
	"gonum.org/v1/gonum/stat/distuv"
)

type sampler func(Map) (any, error)

func compileSampler(c Map, refs map[string]bool) (sampler, error) {
	p := object(c["params"])
	kind := get(c, "sampler_type")
	invalid := fmt.Errorf("请检查 %s 的采样参数", kind)
	if p == nil {
		return nil, invalid
	}
	switch kind {
	case "category":
		values := array(p["values"])
		weights := array(p["weights"])
		if len(values) == 0 || p["weights"] != nil && len(weights) != len(values) {
			return nil, invalid
		}
		cumulative := make([]float64, len(values))
		sum := 0.0
		for i, v := range values {
			if v == nil || object(v) != nil || array(v) != nil {
				return nil, invalid
			}
			weight := 1.0
			if weights != nil {
				var ok bool
				weight, ok = weights[i].(float64)
				if !ok || weight < 0 {
					return nil, invalid
				}
			}
			sum += weight
			cumulative[i] = sum
		}
		if !(sum > 0) || math.IsInf(sum, 0) {
			return nil, invalid
		}
		return func(Map) (any, error) {
			x := rand.Float64() * sum
			i, _ := slices.BinarySearch(cumulative, math.Nextafter(x, math.Inf(1)))
			return values[min(i, len(values)-1)], nil
		}, nil
	case "subcategory":
		key := get(p, "category")
		groups := object(p["values"])
		if key == "" || len(groups) == 0 {
			return nil, invalid
		}
		refs[key] = true
		for _, v := range groups {
			if len(array(v)) == 0 {
				return nil, invalid
			}
		}
		return func(row Map) (any, error) {
			values := array(groups[fmt.Sprint(row[key])])
			if len(values) == 0 {
				return nil, fmt.Errorf("父分类 %s 没有对应的子分类", key)
			}
			return values[rand.IntN(len(values))], nil
		}, nil
	case "uuid":
		return func(Map) (any, error) {
			id := uuid.NewString()
			if p["short_form"] == true {
				id = id[:8]
			}
			if p["uppercase"] == true {
				id = strings.ToUpper(id)
			}
			return get(p, "prefix") + id, nil
		}, nil
	case "datetime", "timedelta":
		return dateSampler(kind, p, refs)
	case "person", "person_from_faker":
		return personSampler(p)
	}

	prob, mean := number(p, "p", -1), number(p, "mean", math.NaN())
	if kind == "bernoulli" || kind == "binomial" || kind == "bernoulli_mixture" {
		if !(prob >= 0 && prob <= 1) {
			return nil, invalid
		}
	}
	places := number(p, "decimal_places", -1)
	if !(places >= -1 && places <= 15 && math.Trunc(places) == places) {
		return nil, invalid
	}
	var draw func() float64
	discrete := false
	switch kind {
	case "uniform":
		lo, hi := number(p, "low", math.NaN()), number(p, "high", math.NaN())
		if !(lo <= hi) || math.IsInf(hi-lo, 0) {
			return nil, invalid
		}
		draw = func() float64 { return lo + (hi-lo)*rand.Float64() }
		if places == 0 && math.Trunc(lo) == lo && math.Trunc(hi) == hi && hi-lo < 1<<53 {
			draw = func() float64 { return lo + float64(rand.Int64N(int64(hi-lo)+1)) }
		}
	case "gaussian":
		sd := number(p, "stddev", -1)
		if !(sd >= 0) || math.IsNaN(mean) {
			return nil, invalid
		}
		draw = func() float64 { return mean + rand.NormFloat64()*sd }
	case "poisson":
		if !(mean >= 0 && mean < 1e12) {
			return nil, invalid
		}
		discrete = true
		draw = func() float64 {
			if mean == 0 {
				return 0
			}
			return distuv.Poisson{Lambda: mean}.Rand()
		}
	case "bernoulli", "binomial":
		n := 1.0
		if kind == "binomial" {
			n = number(p, "n", -1)
		}
		if !(n >= 0 && n <= 1e9 && math.Trunc(n) == n) {
			return nil, invalid
		}
		discrete = true
		draw = func() float64 {
			if n == 0 || prob == 0 {
				return 0
			}
			if prob == 1 {
				return n
			}
			return distuv.Binomial{N: n, P: prob}.Rand()
		}
	case "scipy", "bernoulli_mixture":
		name := get(p, "dist_name")
		dist, err := distribution(name, object(p["dist_params"]))
		if err != nil {
			return nil, err
		}
		draw = func() float64 {
			if kind == "bernoulli_mixture" && rand.Float64() >= prob {
				return 0
			}
			return dist()
		}
	default:
		return nil, fmt.Errorf("暂不支持采样器 %q", kind)
	}
	factor := math.Pow10(int(places))
	return func(Map) (any, error) {
		v := draw()
		if places >= 0 {
			v = math.Round(v*factor) / factor
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, invalid
		}
		if (discrete || places == 0) && v >= math.MinInt64 && v < math.MaxInt64 {
			return int64(v), nil
		}
		return v, nil
	}, nil
}

// JSON recipes name distributions using SciPy's loc/scale parameterization.
// Keep sampling in the Go process and reject unknown families before starting.
func distribution(name string, p Map) (func() float64, error) {
	loc, scale := number(p, "loc", 0), number(p, "scale", 1)
	invalid := fmt.Errorf("分布 %s 的参数无效", name)
	if !(scale > 0) || math.IsNaN(loc) {
		return nil, invalid
	}
	var draw func() float64
	switch name {
	case "norm":
		draw = rand.NormFloat64
	case "uniform":
		draw = rand.Float64
	case "expon":
		draw = rand.ExpFloat64
	case "gamma", "beta", "lognorm", "chi2", "weibull_min", "t":
		key := map[string]string{"gamma": "a", "beta": "a", "lognorm": "s", "chi2": "df", "weibull_min": "c", "t": "df"}[name]
		a := number(p, key, 0)
		if !(a > 0 && a < 1e9) {
			return nil, invalid
		}
		switch name {
		case "gamma":
			draw = distuv.Gamma{Alpha: a, Beta: 1}.Rand
		case "beta":
			b := number(p, "b", 0)
			if !(b > 0 && b < 1e9) {
				return nil, invalid
			}
			draw = distuv.Beta{Alpha: a, Beta: b}.Rand
		case "lognorm":
			draw = distuv.LogNormal{Sigma: a}.Rand
		case "chi2":
			draw = distuv.ChiSquared{K: a}.Rand
		case "t":
			draw = distuv.StudentsT{Nu: a, Sigma: 1}.Rand
		case "weibull_min":
			draw = distuv.Weibull{K: a, Lambda: 1}.Rand
		}
	case "poisson":
		mu := number(p, "mu", -1)
		if !(mu > 0 && mu < 1e12) {
			return nil, invalid
		}
		draw = distuv.Poisson{Lambda: mu}.Rand
	case "binom", "bernoulli":
		prob, n := number(p, "p", -1), number(p, "n", 1)
		if name == "bernoulli" {
			n = 1
		}
		if !(prob >= 0 && prob <= 1 && n > 0 && n <= 1e9 && math.Trunc(n) == n) {
			return nil, invalid
		}
		draw = distuv.Binomial{N: n, P: prob}.Rand
	case "randint":
		lo, hi := number(p, "low", 0), number(p, "high", 0)
		if !(lo < hi && hi-lo <= 1e12 && math.Trunc(lo) == lo && math.Trunc(hi) == hi) {
			return nil, invalid
		}
		draw = func() float64 { return lo + float64(rand.Int64N(int64(hi-lo))) }
	default:
		return nil, fmt.Errorf("未支持的统计分布 %q", name)
	}
	return func() float64 { return loc + draw()*scale }, nil
}

func parseDate(s string) (time.Time, error) {
	for _, layout := range []string{time.DateOnly, time.DateTime, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01", "2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("日期格式无效，请输入 YYYY-MM-DD 或完整日期时间")
}
func dateSampler(kind string, p Map, refs map[string]bool) (sampler, error) {
	unit := get(p, "unit")
	if unit == "" {
		unit = "D"
	}
	seconds := map[string]int64{"D": 86400, "h": 3600, "m": 60, "s": 1}[unit]
	invalid := errors.New("日期单位或起止范围无效")
	layout := time.DateOnly
	if seconds > 0 && seconds < 86400 {
		layout = time.DateTime
	}
	if kind == "timedelta" {
		key := get(p, "reference_column_name")
		lo, hi := number(p, "dt_min", math.NaN()), number(p, "dt_max", math.NaN())
		if key == "" || seconds == 0 || !(lo <= hi && math.Abs(lo) < 1e7 && math.Abs(hi) < 1e7 && math.Trunc(lo) == lo && math.Trunc(hi) == hi) {
			return nil, invalid
		}
		refs[key] = true
		return func(row Map) (any, error) {
			start, e := parseDate(get(row, key))
			if e != nil {
				return nil, e
			}
			shift := int64(lo) + rand.Int64N(int64(hi-lo)+1)
			return time.Unix(start.Unix()+shift*seconds, 0).In(start.Location()).Format(layout), nil
		}, nil
	}
	start, e := parseDate(get(p, "start"))
	if e != nil {
		return nil, e
	}
	end, e := parseDate(get(p, "end"))
	if e != nil {
		return nil, e
	}
	if start.After(end) {
		return nil, invalid
	}
	if seconds == 0 {
		if unit != "Y" && unit != "M" {
			return nil, invalid
		}
		step := 1
		if unit == "Y" {
			step = 12
		}
		months := ((end.Year()-start.Year())*12 + int(end.Month()-start.Month())) / step
		if start.AddDate(0, months*step, 0).After(end) {
			months--
		}
		return func(Map) (any, error) { return start.AddDate(0, rand.IntN(months+1)*step, 0).Format(layout), nil }, nil
	}
	ticks := (end.Unix() - start.Unix()) / seconds
	return func(Map) (any, error) {
		return time.Unix(start.Unix()+rand.Int64N(ticks+1)*seconds, 0).In(start.Location()).Format(layout), nil
	}, nil
}

// Person data is synthetic. No demographics, contact records or weights are
// downloaded when a recipe contains a person column.
func personSampler(p Map) (sampler, error) {
	lo, hi := 18, 90
	if p["age_range"] != nil {
		bounds := array(p["age_range"])
		if len(bounds) != 2 {
			return nil, errors.New("年龄范围需要两个数字")
		}
		a, ok := bounds[0].(float64)
		b, ok2 := bounds[1].(float64)
		if !ok || !ok2 || a < 0 || b > 125 || a > b || a != math.Trunc(a) || b != math.Trunc(b) {
			return nil, errors.New("年龄范围无效")
		}
		lo, hi = int(a), int(b)
	}
	choose := func(values []any) any { return values[rand.IntN(len(values))] }
	return func(Map) (any, error) {
		sex, city := get(p, "sex"), get(p, "city")
		if sex == "" {
			sex = gofakeit.Gender()
		}
		if a := array(p["city"]); len(a) > 0 {
			city, _ = choose(a).(string)
		}
		given, family, job := gofakeit.FirstName(), gofakeit.LastName(), gofakeit.JobTitle()
		name := given + " " + family
		if strings.HasPrefix(strings.ToLower(get(p, "locale")), "zh") {
			if city == "" {
				city = choose([]any{"杭州", "成都", "上海", "广州", "南京", "西安", "武汉", "北京"}).(string)
			}
			family = choose([]any{"张", "林", "陈", "周", "吴", "宋", "黄", "刘", "王", "赵", "方", "孙"}).(string)
			given = choose([]any{"雨", "安", "子", "知", "亦", "明", "宇", "若", "思", "海"}).(string) + choose([]any{"宁", "辰", "然", "文", "航", "晓", "瑶", "岚", "琪", "洋"}).(string)
			job = choose([]any{"工程师", "设计师", "教师", "护士", "会计", "编辑", "研究员", "厨师"}).(string)
			name = family + given
		}
		if city == "" {
			city = gofakeit.City()
		}
		person := Map{"first_name": given, "last_name": family, "name": name, "full_name": name, "sex": sex, "age": lo + rand.IntN(hi-lo+1), "city": city, "occupation": job, "email": uuid.NewString()[:12] + "@example.org"}
		for k, v := range object(p["select_field_values"]) {
			if a := array(v); len(a) > 0 {
				person[k] = choose(a)
			}
		}
		return person, nil
	}, nil
}
