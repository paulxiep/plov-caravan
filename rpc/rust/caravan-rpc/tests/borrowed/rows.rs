// The rows of the borrowed-defaults tests, each read by the `rows!` macro of
// the file that includes this one: the method and its call builder; the
// default as the borrowed parameter writes it; the borrowed type and the
// owned type; the default's JSON; how the method makes the owned value it
// returns from the borrowed one; a supplied argument, borrowed; its JSON.

rows! {
    // `&str`.
    s_lit s_lit_call [default = "x"] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_to_string s_to_string_call [default = "x".to_string()] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_to_owned s_to_owned_call [default = "x".to_owned()] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_into s_into_call [default = "x".into()] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_from s_from_call [default = String::from("x")] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_new s_new_call [default = String::new()] [&str] [String] "\"\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    s_json s_json_call [default(json = "\"x\"")] [&str] [String] "\"x\""
        (|p: &str| p.to_string()) ("yz") "\"yz\"";
    // `&[u8]`: bytes.
    b_ref b_ref_call [default = &[72, 105]] [&[u8]] [Vec<u8>] "\"SGk=\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    b_empty b_empty_call [default = &[]] [&[u8]] [Vec<u8>] "\"\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    b_array b_array_call [default = [72, 105]] [&[u8]] [Vec<u8>] "\"SGk=\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    b_vec b_vec_call [default = vec![72, 105]] [&[u8]] [Vec<u8>] "\"SGk=\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    b_vec_new b_vec_new_call [default = Vec::new()] [&[u8]] [Vec<u8>] "\"\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    b_json b_json_call [default(json = "\"SGk=\"")] [&[u8]] [Vec<u8>] "\"SGk=\""
        (|p: &[u8]| p.to_vec()) (&[1u8, 2]) "\"AQI=\"";
    // `&[T]`.
    l_ref l_ref_call [default = &[1, 2]] [&[i64]] [Vec<i64>] "[1,2]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_array l_array_call [default = [1, 2]] [&[i64]] [Vec<i64>] "[1,2]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_vec l_vec_call [default = vec![1, 2]] [&[i64]] [Vec<i64>] "[1,2]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_vec_new l_vec_new_call [default = Vec::new()] [&[i64]] [Vec<i64>] "[]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_empty l_empty_call [default = &[]] [&[i64]] [Vec<i64>] "[]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_json l_json_call [default(json = "[1,2]")] [&[i64]] [Vec<i64>] "[1,2]"
        (|p: &[i64]| p.to_vec()) (&[7i64]) "[7]";
    l_struct l_struct_call [default(json = "[{\"active\":true}]")] [&[Filter]] [Vec<Filter>] "[{\"active\":true}]"
        (|p: &[Filter]| p.to_vec()) (&[Filter { active: false }]) "[{\"active\":false}]";
    l_float l_float_call [default = &[0.5, 1e21]] [&[f64]] [Vec<f64>] "[0.5,1e21]"
        (|p: &[f64]| p.to_vec()) (&[2.5f64]) "[2.5]";
    // `&[&str]`.
    ss_ref ss_ref_call [default = &["a", "b"]] [&[&str]] [Vec<String>] "[\"a\",\"b\"]"
        (|p: &[&str]| p.iter().map(|s| s.to_string()).collect::<Vec<_>>()) (&["c"]) "[\"c\"]";
    ss_vec ss_vec_call [default = vec!["a", "b"]] [&[&str]] [Vec<String>] "[\"a\",\"b\"]"
        (|p: &[&str]| p.iter().map(|s| s.to_string()).collect::<Vec<_>>()) (&["c"]) "[\"c\"]";
    ss_owned ss_owned_call [default = vec!["a".to_string(), String::from("b")]] [&[&str]] [Vec<String>] "[\"a\",\"b\"]"
        (|p: &[&str]| p.iter().map(|s| s.to_string()).collect::<Vec<_>>()) (&["c"]) "[\"c\"]";
    ss_vec_new ss_vec_new_call [default = Vec::new()] [&[&str]] [Vec<String>] "[]"
        (|p: &[&str]| p.iter().map(|s| s.to_string()).collect::<Vec<_>>()) (&["c"]) "[\"c\"]";
    ss_json ss_json_call [default(json = "[\"a\",\"b\"]")] [&[&str]] [Vec<String>] "[\"a\",\"b\"]"
        (|p: &[&str]| p.iter().map(|s| s.to_string()).collect::<Vec<_>>()) (&["c"]) "[\"c\"]";
    // `&[&[u8]]`: a list of bytes.
    bb_ref bb_ref_call [default = &[&[72, 105], &[]]] [&[&[u8]]] [Vec<Vec<u8>>] "[\"SGk=\",\"\"]"
        (|p: &[&[u8]]| p.iter().map(|b| b.to_vec()).collect::<Vec<_>>()) (&[&[1u8, 2][..]]) "[\"AQI=\"]";
    bb_vec bb_vec_call [default = vec![vec![72, 105], Vec::new()]] [&[&[u8]]] [Vec<Vec<u8>>] "[\"SGk=\",\"\"]"
        (|p: &[&[u8]]| p.iter().map(|b| b.to_vec()).collect::<Vec<_>>()) (&[&[1u8, 2][..]]) "[\"AQI=\"]";
    bb_json bb_json_call [default(json = "[\"SGk=\",\"\"]")] [&[&[u8]]] [Vec<Vec<u8>>] "[\"SGk=\",\"\"]"
        (|p: &[&[u8]]| p.iter().map(|b| b.to_vec()).collect::<Vec<_>>()) (&[&[1u8, 2][..]]) "[\"AQI=\"]";
    // `Option<&str>`.
    os_none os_none_call [default = None] [Option<&str>] [Option<String>] "null"
        (|p: Option<&str>| p.map(str::to_string)) (Some("yz")) "\"yz\"";
    os_some os_some_call [default = Some("x")] [Option<&str>] [Option<String>] "\"x\""
        (|p: Option<&str>| p.map(str::to_string)) (None) "null";
    os_owned os_owned_call [default = Some("x".to_string())] [Option<&str>] [Option<String>] "\"x\""
        (|p: Option<&str>| p.map(str::to_string)) (Some("yz")) "\"yz\"";
    os_json os_json_call [default(json = "\"x\"")] [Option<&str>] [Option<String>] "\"x\""
        (|p: Option<&str>| p.map(str::to_string)) (Some("yz")) "\"yz\"";
    os_null os_null_call [default(json = "null")] [Option<&str>] [Option<String>] "null"
        (|p: Option<&str>| p.map(str::to_string)) (Some("yz")) "\"yz\"";
    // `Option<&[u8]>`.
    ob_none ob_none_call [default = None] [Option<&[u8]>] [Option<Vec<u8>>] "null"
        (|p: Option<&[u8]>| p.map(<[u8]>::to_vec)) (Some(&[1u8, 2][..])) "\"AQI=\"";
    ob_some ob_some_call [default = Some(&[72, 105])] [Option<&[u8]>] [Option<Vec<u8>>] "\"SGk=\""
        (|p: Option<&[u8]>| p.map(<[u8]>::to_vec)) (None) "null";
    ob_vec ob_vec_call [default = Some(vec![72, 105])] [Option<&[u8]>] [Option<Vec<u8>>] "\"SGk=\""
        (|p: Option<&[u8]>| p.map(<[u8]>::to_vec)) (Some(&[1u8, 2][..])) "\"AQI=\"";
    ob_json ob_json_call [default(json = "\"SGk=\"")] [Option<&[u8]>] [Option<Vec<u8>>] "\"SGk=\""
        (|p: Option<&[u8]>| p.map(<[u8]>::to_vec)) (Some(&[1u8, 2][..])) "\"AQI=\"";
    // `&T`.
    r_struct r_struct_call [default(json = "{\"active\":true}")] [&Filter] [Filter] "{\"active\":true}"
        (|p: &Filter| p.clone()) (&Filter { active: false }) "{\"active\":false}";
    r_enum r_enum_call [default(json = "\"light\"")] [&Shade] [Shade] "\"light\""
        (|p: &Shade| *p) (&Shade::DarkGray) "\"dark_gray\"";
    r_int r_int_call [default = 3] [&i64] [i64] "3"
        (|p: &i64| *p) (&7i64) "7";
    r_int_json r_int_json_call [default(json = "3")] [&i64] [i64] "3"
        (|p: &i64| *p) (&7i64) "7";
    r_float r_float_call [default(json = "1.50")] [&f64] [f64] "1.5"
        (|p: &f64| *p) (&2.5f64) "2.5";
    r_string r_string_call [default = "x"] [&String] [String] "\"x\""
        (|p: &String| p.clone()) (&String::from("yz")) "\"yz\"";
    r_string_owned r_string_owned_call [default = "x".to_string()] [&String] [String] "\"x\""
        (|p: &String| p.clone()) (&String::from("yz")) "\"yz\"";
    r_vec r_vec_call [default = vec![1, 2]] [&Vec<i64>] [Vec<i64>] "[1,2]"
        (|p: &Vec<i64>| p.clone()) (&vec![7i64]) "[7]";
    r_vec_ref r_vec_ref_call [default = &[1, 2]] [&Vec<i64>] [Vec<i64>] "[1,2]"
        (|p: &Vec<i64>| p.clone()) (&vec![7i64]) "[7]";
    r_vec_json r_vec_json_call [default(json = "[1,2]")] [&Vec<i64>] [Vec<i64>] "[1,2]"
        (|p: &Vec<i64>| p.clone()) (&vec![7i64]) "[7]";
    r_hash r_hash_call [default(json = "{\"k\":1}")] [&HashMap<String, i64>] [HashMap<String, i64>] "{\"k\":1}"
        (|p: &HashMap<String, i64>| p.clone()) (&HashMap::from([(String::from("j"), 7i64)])) "{\"j\":7}";
    r_tree r_tree_call [default(json = "{\"k\":1}")] [&BTreeMap<String, i64>] [BTreeMap<String, i64>] "{\"k\":1}"
        (|p: &BTreeMap<String, i64>| p.clone()) (&BTreeMap::from([(String::from("j"), 7i64)])) "{\"j\":7}";
    r_opt_none r_opt_none_call [default = None] [&Option<String>] [Option<String>] "null"
        (|p: &Option<String>| p.clone()) (&Some(String::from("yz"))) "\"yz\"";
    r_opt_some r_opt_some_call [default = Some("x")] [&Option<String>] [Option<String>] "\"x\""
        (|p: &Option<String>| p.clone()) (&None) "null";
    r_box r_box_call [default(json = "3")] [&Box<i64>] [Box<i64>] "3"
        (|p: &Box<i64>| p.clone()) (&Box::new(7i64)) "7";
    r_bytes r_bytes_call [default = vec![72, 105]] [&Bytes] [Bytes] "\"SGk=\""
        (|p: &Bytes| p.clone()) (&Bytes(vec![1, 2])) "\"AQI=\"";
    r_bytes_json r_bytes_json_call [default(json = "\"SGk=\"")] [&Bytes] [Bytes] "\"SGk=\""
        (|p: &Bytes| p.clone()) (&Bytes(vec![1, 2])) "\"AQI=\"";
}
